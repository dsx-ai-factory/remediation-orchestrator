// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package llmclient provides LLM chat capabilities through a configured
// /chat/completions endpoint.
//
// The Service in this package is a connection/execution engine: it knows how
// to authenticate against the configured endpoint and drive a model ladder with
// retry/fallback bookkeeping, but it has no knowledge of capability tiers or
// default models. Callers (typically modules/llm.Module) are responsible for
// resolving capabilities/defaults into a fully-populated ChatArgs before
// invoking the Service.
package llmclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

const MaxRetriesPerModel = 3

// chatProgress tracks the progress of a chat request across activity
// heartbeats. It carries the resolved model ladder plus the per-invocation
// reasoning_effort; all other per-call parameters live on ChatArgs.
type chatProgress struct {
	ModelIndex           int
	AttemptedModels      []string
	ReasoningEffort      string
	Capability           string
	Retries              int
	Fallbacks            int
	CurrentModelAttempts int
	StartTime            time.Time
}

// Config holds the connection-level settings for the Service. Model
// selection, capability ladders and sampling defaults are intentionally not
// part of this struct -- they belong to the caller (see modules/llm).
type Config struct {
	APIKey  string `toml:"api_key"`
	BaseURL string `toml:"base_url"`
}

func (c Config) Validate() error {
	if c.APIKey == "" {
		return fmt.Errorf("api_key is required")
	}
	if strings.TrimSpace(c.BaseURL) == "" {
		return fmt.Errorf("base_url is required")
	}
	return nil
}

// Message represents a single message in a chat conversation.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// ChatArgs is the per-invocation input to the Service. Callers must populate
// Model (the primary model to try) and may supply AttemptModels as the full
// fallback ladder -- the Service walks that ladder on retryable failures.
// Sampling parameters (Temperature, TopP, MaxTokens, ReasoningEffort) are
// passed straight through to the configured endpoint.
type ChatArgs struct {
	Messages   []Message `json:"messages"`
	CallerName string    `json:"caller_name"`

	Model         string   `json:"model"`
	AttemptModels []string `json:"attempt_models,omitempty"`

	// Capability is the resolved capability tier name (e.g. "standard",
	// "high_reasoning"). The Service does not use it for routing — it is
	// passed through to metrics and ChatResult for observability.
	Capability string `json:"capability,omitempty"`

	Temperature     float32 `json:"temperature,omitempty"`
	TopP            float32 `json:"top_p,omitempty"`
	MaxTokens       int     `json:"max_tokens,omitempty"`
	ReasoningEffort string  `json:"reasoning_effort,omitempty"`
}

type ChatResult struct {
	Response         string  `json:"response"`
	AssistantMessage Message `json:"assistant_message"`

	Model           string `json:"model,omitempty"`
	Capability      string `json:"capability,omitempty"`
	CallerName      string `json:"caller_name,omitempty"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`

	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`

	Retries        int     `json:"retries,omitempty"`
	Fallbacks      int     `json:"fallbacks,omitempty"`
	ElapsedSeconds float64 `json:"elapsed_seconds,omitempty"`
}

// chatRequest is the JSON body sent to the configured /chat/completions endpoint.
type chatRequest struct {
	Model           string    `json:"model"`
	Messages        []Message `json:"messages"`
	Temperature     float32   `json:"temperature,omitempty"`
	TopP            float32   `json:"top_p,omitempty"`
	MaxTokens       int       `json:"max_tokens,omitempty"`
	Stream          bool      `json:"stream"`
	ReasoningEffort string    `json:"reasoning_effort,omitempty"`
}

type chatResponse struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	Model   string `json:"model"`
	Choices []struct {
		Index   int `json:"index"`
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	return e.Body
}

// Service is the LLM service implementation.
type Service struct {
	cfg        Config
	httpClient *http.Client
	chat       temporalutil.ExecuteActivityFunc[ChatArgs, ChatResult]
	metrics    *llmMetrics
}

// NewService creates and returns a new LLM service.
func NewService(cfg *Config, name string, w worker.Worker) (*Service, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config cannot be nil")
	}

	c := *cfg
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	metrics, err := newLLMMetrics()
	if err != nil {
		return nil, fmt.Errorf("failed to create LLM metrics: %w", err)
	}

	s := &Service{
		cfg:        c,
		httpClient: &http.Client{Timeout: 5 * time.Minute},
		metrics:    metrics,
	}

	chatTimeout := temporalutil.Timeout{
		StartToClose:     6 * time.Minute,
		ScheduleToClose:  30 * time.Minute,
		HeartbeatTimeout: 30 * time.Second,
	}

	s.chat = temporalutil.RegisterActivity(w, name, "chat", s.chatActivity, chatTimeout,
		temporalutil.WithActivityRetryPolicy(&temporal.RetryPolicy{
			InitialInterval:    500 * time.Millisecond,
			BackoffCoefficient: 1.5,
			MaximumInterval:    10 * time.Second,
			MaximumAttempts:    10,
		}))
	return s, nil
}

// Chat sends a chat completion request.
func (s *Service) Chat(ctx context.Context, args ChatArgs) (*ChatResult, error) {
	return s.chatActivity(ctx, args)
}

// ChatFromWorkflow executes chat as a Temporal activity, suitable for calling
// from workflow code (e.g. Starlark scripts).
func (s *Service) ChatFromWorkflow(ctx workflow.Context, args ChatArgs) (*ChatResult, error) {
	return s.chat(ctx, args).Get(ctx)
}

func (s *Service) chatActivity(ctx context.Context, args ChatArgs) (*ChatResult, error) {
	if !activity.IsActivity(ctx) {
		return nil, fmt.Errorf("chatActivity must be called from an activity context")
	}

	if len(args.Messages) == 0 {
		return nil, fmt.Errorf("messages cannot be empty")
	}

	attemptModels := BuildAttemptList(args.Model, args.AttemptModels)
	if len(attemptModels) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("no models available (model=%q attempt_models=%v)", args.Model, args.AttemptModels),
			"", nil)
	}

	var progress chatProgress
	newProgress := func() chatProgress {
		return chatProgress{
			ModelIndex:           0,
			AttemptedModels:      attemptModels,
			ReasoningEffort:      args.ReasoningEffort,
			Capability:           args.Capability,
			CurrentModelAttempts: 0,
			StartTime:            time.Now(),
		}
	}
	if !activity.HasHeartbeatDetails(ctx) {
		progress = newProgress()
	} else if err := activity.GetHeartbeatDetails(ctx, &progress); err != nil {
		slog.WarnContext(ctx, "failed to restore heartbeat progress, starting fresh", "error", err)
		progress = newProgress()
	}

	if progress.ModelIndex >= len(progress.AttemptedModels) {
		lastModel := ""
		if len(progress.AttemptedModels) > 0 {
			lastModel = progress.AttemptedModels[len(progress.AttemptedModels)-1]
		}
		elapsed := time.Since(progress.StartTime)
		s.metrics.recordFailure(ctx, args.CallerName, args.Capability, lastModel, progress.Retries, progress.Fallbacks, elapsed.Seconds())
		allExhaustedErr := fmt.Errorf("all models exhausted (attempted=%v)", progress.AttemptedModels)
		return nil, temporal.NewNonRetryableApplicationError(allExhaustedErr.Error(), "", nil)
	}

	currentModel := progress.AttemptedModels[progress.ModelIndex]
	activity.RecordHeartbeat(ctx, progress)

	heartbeatDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatDone:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				activity.RecordHeartbeat(ctx, progress)
			}
		}
	}()

	resp, err := s.doChat(ctx, currentModel, progress.ReasoningEffort, args)
	close(heartbeatDone)

	if err == nil {
		elapsed := time.Since(progress.StartTime)

		content := ""
		if len(resp.Choices) > 0 {
			content = resp.Choices[0].Message.Content
		}
		result := &ChatResult{
			Response:         content,
			AssistantMessage: Message{Role: "assistant", Content: content},
			Model:            currentModel,
			Capability:       args.Capability,
			CallerName:       args.CallerName,
			ReasoningEffort:  progress.ReasoningEffort,
			InputTokens:      resp.Usage.PromptTokens,
			OutputTokens:     resp.Usage.CompletionTokens,
			Retries:          progress.Retries,
			Fallbacks:        progress.Fallbacks,
			ElapsedSeconds:   elapsed.Seconds(),
		}
		s.metrics.recordSuccess(ctx, result)
		return result, nil
	}

	if isTransientError(err) {
		progress.Retries++
		progress.CurrentModelAttempts++

		if progress.CurrentModelAttempts >= MaxRetriesPerModel {
			progress.ModelIndex++
			progress.CurrentModelAttempts = 0
			progress.Fallbacks++
			activity.RecordHeartbeat(ctx, progress)
			return nil, temporal.NewApplicationErrorWithCause(fmt.Sprintf("transient error with model %s, falling back to next model", currentModel), "", err)
		}

		activity.RecordHeartbeat(ctx, progress)
		return nil, temporal.NewApplicationErrorWithCause(fmt.Sprintf("transient error with model %s (attempt %d/%d)", currentModel, progress.CurrentModelAttempts, MaxRetriesPerModel), "", err)
	}

	progress.ModelIndex++
	progress.CurrentModelAttempts = 0
	progress.Fallbacks++
	activity.RecordHeartbeat(ctx, progress)
	return nil, temporal.NewApplicationErrorWithCause(fmt.Sprintf("non-transient error with model %s, trying next", currentModel), "", err)
}

func (s *Service) doChat(ctx context.Context, model, reasoningEffort string, args ChatArgs) (*chatResponse, error) {
	reqBody := chatRequest{
		Model:           model,
		Messages:        args.Messages,
		Temperature:     args.Temperature,
		TopP:            args.TopP,
		MaxTokens:       args.MaxTokens,
		Stream:          false,
		ReasoningEffort: reasoningEffort,
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	url := strings.TrimRight(s.cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.cfg.APIKey)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, &APIError{StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	var result chatResponse
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	if len(result.Choices) == 0 {
		return nil, fmt.Errorf("no choices in response")
	}

	return &result, nil
}

// BuildAttemptList returns the de-duplicated ordered list of models the
// Service should try, starting with `primary` (if non-empty) followed by the
// entries of `ladder`. Exported so that callers building ChatArgs can share
// the same ordering semantics if they wish.
func BuildAttemptList(primary string, ladder []string) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" {
			return
		}
		if _, ok := seen[m]; ok {
			return
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	add(primary)
	for _, m := range ladder {
		add(m)
	}
	return out
}

func isTransientError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.StatusCode == http.StatusTooManyRequests {
			return true
		}
		if apiErr.StatusCode >= 500 && apiErr.StatusCode <= 599 {
			return true
		}
	}
	return false
}
