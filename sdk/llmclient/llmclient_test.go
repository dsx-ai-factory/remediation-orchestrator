// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package llmclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestBuildAttemptList(t *testing.T) {
	tests := []struct {
		name    string
		primary string
		ladder  []string
		want    []string
	}{
		{
			name:    "primary only",
			primary: "a",
			ladder:  nil,
			want:    []string{"a"},
		},
		{
			name:    "ladder only",
			primary: "",
			ladder:  []string{"a", "b"},
			want:    []string{"a", "b"},
		},
		{
			name:    "primary prepended to ladder",
			primary: "explicit",
			ladder:  []string{"a", "b"},
			want:    []string{"explicit", "a", "b"},
		},
		{
			name:    "duplicate primary is deduped",
			primary: "a",
			ladder:  []string{"a", "b"},
			want:    []string{"a", "b"},
		},
		{
			name:    "duplicates within ladder are deduped",
			primary: "",
			ladder:  []string{"a", "b", "a"},
			want:    []string{"a", "b"},
		},
		{
			name:    "whitespace entries skipped",
			primary: "  ",
			ladder:  []string{"", "a", "   "},
			want:    []string{"a"},
		},
		{
			name:    "empty primary and ladder",
			primary: "",
			ladder:  nil,
			want:    nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := BuildAttemptList(tt.primary, tt.ladder)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("BuildAttemptList(%q, %v) = %v, want %v", tt.primary, tt.ladder, got, tt.want)
			}
		})
	}
}

func TestIsTransientError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected bool
	}{
		{"nil error", nil, false},
		{"429 Too Many Requests", &APIError{StatusCode: 429, Body: "rate limited"}, true},
		{"500 Internal Server Error", &APIError{StatusCode: 500, Body: "server error"}, true},
		{"502 Bad Gateway", &APIError{StatusCode: 502, Body: "bad gateway"}, true},
		{"503 Service Unavailable", &APIError{StatusCode: 503, Body: "unavailable"}, true},
		{"400 Bad Request", &APIError{StatusCode: 400, Body: "bad request"}, false},
		{"401 Unauthorized", &APIError{StatusCode: 401, Body: "unauthorized"}, false},
		{"404 Not Found", &APIError{StatusCode: 404, Body: "not found"}, false},
		{"context deadline exceeded", context.DeadlineExceeded, true},
		{"context canceled", context.Canceled, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isTransientError(tt.err)
			if result != tt.expected {
				t.Fatalf("isTransientError(%v) = %v, want %v", tt.err, result, tt.expected)
			}
		})
	}
}

func TestDoChat_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("expected Authorization header 'Bearer test-key', got %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("expected Content-Type 'application/json', got %q", r.Header.Get("Content-Type"))
		}

		var req chatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("failed to decode request: %v", err)
		}
		if req.Model != "test-model" {
			t.Errorf("expected model 'test-model', got %q", req.Model)
		}

		resp := chatResponse{
			Choices: []struct {
				Index   int `json:"index"`
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			}{
				{Message: struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				}{Role: "assistant", Content: "Hello!"}},
			},
			Usage: struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
				TotalTokens      int `json:"total_tokens"`
			}{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cfg := Config{
		APIKey:  "test-key",
		BaseURL: server.URL,
	}

	s := &Service{cfg: cfg, httpClient: server.Client()}

	args := ChatArgs{Messages: []Message{{Role: "user", Content: "Hi"}}}
	resp, err := s.doChat(context.Background(), "test-model", "", args)
	if err != nil {
		t.Fatalf("doChat failed: %v", err)
	}

	if len(resp.Choices) == 0 {
		t.Fatal("expected at least one choice")
	}
	if resp.Choices[0].Message.Content != "Hello!" {
		t.Errorf("expected content 'Hello!', got %q", resp.Choices[0].Message.Content)
	}
	if resp.Usage.PromptTokens != 10 {
		t.Errorf("expected 10 prompt tokens, got %d", resp.Usage.PromptTokens)
	}
	if resp.Usage.CompletionTokens != 5 {
		t.Errorf("expected 5 completion tokens, got %d", resp.Usage.CompletionTokens)
	}
}

func TestDoChat_ServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"error": "internal server error"}`))
	}))
	defer server.Close()

	cfg := Config{
		APIKey:  "test-key",
		BaseURL: server.URL,
	}

	s := &Service{cfg: cfg, httpClient: server.Client()}

	args := ChatArgs{Messages: []Message{{Role: "user", Content: "Hi"}}}
	_, err := s.doChat(context.Background(), "test-model", "", args)
	if err == nil {
		t.Fatal("expected error on 500 response")
	}

	apiErr, ok := err.(*APIError)
	if !ok {
		t.Fatalf("expected APIError, got %T", err)
	}
	if apiErr.StatusCode != 500 {
		t.Errorf("expected status code 500, got %d", apiErr.StatusCode)
	}
}

func TestDoChat_ReasoningEffort(t *testing.T) {
	var capturedEffort string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		json.NewDecoder(r.Body).Decode(&req)
		capturedEffort = req.ReasoningEffort

		resp := chatResponse{
			Choices: []struct {
				Index   int `json:"index"`
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			}{
				{Message: struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				}{Role: "assistant", Content: "ok"}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cfg := Config{
		APIKey:  "test-key",
		BaseURL: server.URL,
	}

	s := &Service{cfg: cfg, httpClient: server.Client()}

	args := ChatArgs{Messages: []Message{{Role: "user", Content: "Hi"}}}
	_, err := s.doChat(context.Background(), "test-model", "high", args)
	if err != nil {
		t.Fatalf("doChat failed: %v", err)
	}

	if capturedEffort != "high" {
		t.Errorf("expected reasoning_effort 'high', got %q", capturedEffort)
	}
}

// Struct-level regression guard on the ReasoningEffort propagation chain
// into ChatResult. Reflection-only because chatActivity needs an
// activity.Context with no precedent in this package's tests.
func TestChatResult_ReasoningEffortField(t *testing.T) {
	r := ChatResult{ReasoningEffort: "high"}
	if r.ReasoningEffort != "high" {
		t.Errorf("ReasoningEffort field accessor: got %q, want high", r.ReasoningEffort)
	}
	field, ok := reflect.TypeOf(r).FieldByName("ReasoningEffort")
	if !ok {
		t.Fatal("ChatResult.ReasoningEffort field missing")
	}
	if got := field.Tag.Get("json"); got != "reasoning_effort,omitempty" {
		t.Errorf("json tag: got %q, want reasoning_effort,omitempty", got)
	}
}

func TestDoChat_SamplingParamsFromArgs(t *testing.T) {
	var captured chatRequest

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&captured)
		resp := chatResponse{
			Choices: []struct {
				Index   int `json:"index"`
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			}{
				{Message: struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				}{Role: "assistant", Content: "ok"}},
			},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cfg := Config{
		APIKey:  "test-key",
		BaseURL: server.URL,
	}

	s := &Service{cfg: cfg, httpClient: server.Client()}

	args := ChatArgs{
		Messages:    []Message{{Role: "user", Content: "Hi"}},
		Temperature: 0.7,
		TopP:        0.9,
		MaxTokens:   256,
	}
	if _, err := s.doChat(context.Background(), "test-model", "", args); err != nil {
		t.Fatalf("doChat failed: %v", err)
	}

	if captured.Temperature != 0.7 {
		t.Errorf("expected temperature 0.7, got %v", captured.Temperature)
	}
	if captured.TopP != 0.9 {
		t.Errorf("expected top_p 0.9, got %v", captured.TopP)
	}
	if captured.MaxTokens != 256 {
		t.Errorf("expected max_tokens 256, got %v", captured.MaxTokens)
	}
}

func TestDoChat_NoChoices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := chatResponse{
			Choices: []struct {
				Index   int `json:"index"`
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			}{},
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	cfg := Config{
		APIKey:  "test-key",
		BaseURL: server.URL,
	}

	s := &Service{cfg: cfg, httpClient: server.Client()}

	args := ChatArgs{Messages: []Message{{Role: "user", Content: "Hi"}}}
	_, err := s.doChat(context.Background(), "test-model", "", args)
	if err == nil {
		t.Fatal("expected error when no choices returned")
	}
}

func TestConfig_Validate(t *testing.T) {
	tests := []struct {
		name        string
		cfg         Config
		wantErr     bool
		wantErrText string
	}{
		{
			name:    "missing api_key",
			cfg:     Config{},
			wantErr: true,
		},
		{
			name: "missing base_url",
			cfg: Config{
				APIKey: "key",
			},
			wantErr:     true,
			wantErrText: "base_url is required",
		},
		{
			name: "valid",
			cfg: Config{
				APIKey:  "key",
				BaseURL: "https://api.example.com/v1/",
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && tt.wantErrText != "" && err.Error() != tt.wantErrText {
				t.Errorf("Validate() error = %q, want %q", err, tt.wantErrText)
			}
		})
	}
}
