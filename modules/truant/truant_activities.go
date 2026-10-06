// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package truant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

// entrypointProvider is the narrow slice of the store interface used by the
// fact-check trigger activities to look up registered Starlark callbacks.
type entrypointProvider interface {
	GetLatestEntrypoints(ctx context.Context, et scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error)
}

type truantActivities struct {
	url             url.URL
	httpClient      *http.Client
	entrypoints     entrypointProvider
	taskQueue       string
	executeWorkflow func(context.Context, core.WorkflowExecutionRequest) (client.WorkflowRun, error)
}

func (ta *truantActivities) logger(ctx context.Context) log.Logger {
	if activity.IsActivity(ctx) {
		return activity.GetLogger(ctx)
	}
	return slog.Default()
}

type getLatestFactCheckResultsArgs struct {
	ClusterID string
	Since     time.Time
}

func (ta *truantActivities) GetLatestFactCheckResults(ctx context.Context, args getLatestFactCheckResultsArgs) (*FactCheckRun, error) {
	url := ta.url.JoinPath("api/v0/fact-check/results", args.ClusterID, "latest")
	if !args.Since.IsZero() {
		q := url.Query()
		q.Set("since", args.Since.UTC().Format(time.RFC3339))
		url.RawQuery = q.Encode()
	}

	ta.logger(ctx).Info("getting latest fact check results", "url", url.String())
	req, err := http.NewRequestWithContext(ctx, "GET", url.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := ta.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get latest fact check results: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	} else if resp.StatusCode != http.StatusOK {
		bodyBytes, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, fmt.Errorf("failed to read response body: %w: %w", readErr, err)
		}
		return nil, fmt.Errorf("failed to get latest fact check results: %s: %s", resp.Status, string(bodyBytes))
	}
	var result FactCheckRun
	err = json.NewDecoder(resp.Body).Decode(&result)
	if err != nil {
		return nil, fmt.Errorf("failed to decode response body: %w", err)
	}

	return &result, nil
}

type (
	triggerOnFactCheckDrainNodeCallbacksArgs struct {
		Node        *slurm.Node
		DrainReason string
	}
	triggerOnFactCheckDrainNodeCallbacksResult struct{}
)

func (ta *truantActivities) triggerOnFactCheckDrainNodeCallbacks(ctx context.Context, args triggerOnFactCheckDrainNodeCallbacksArgs) (*triggerOnFactCheckDrainNodeCallbacksResult, error) {
	callbacks, err := ta.entrypoints.GetLatestEntrypoints(ctx, scriptrt.EntrypointTypeOnFactCheckDrainNode)
	if err != nil {
		return nil, fmt.Errorf("failed to get on_fact_check_drain_node callbacks: %w", err)
	}

	// With use_entrypoints=true the action handler relies on registered callbacks to perform the
	// drain. Zero callbacks means the configuration is broken (script failed to load, registration
	// missing/renamed) and there is no work to retry into existence, so fail the activity
	// non-retryably so the action handler records it in the fact-check error metric.
	if len(callbacks) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			"no on_fact_check_drain_node callbacks registered; verify the workflow script loaded and called truant.on_fact_check_drain_node",
			"NoOnFactCheckDrainNodeCallbacksRegistered",
			nil,
		)
	}

	errs := make([]error, 0)
	for _, callback := range callbacks {
		if err := ta.triggerOnFactCheckDrainNodeCallback(ctx, args, callback); err != nil {
			errs = append(errs, fmt.Errorf("error in script %q and callback %q: %w", callback.ScriptName(), callback.Name(), err))
		}
	}

	if len(errs) > 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failed to trigger some on_fact_check_drain_node callbacks: %v", errs),
			"FailedToTriggerSomeOnFactCheckDrainNodeCallbacks",
			nil,
		)
	}

	return &triggerOnFactCheckDrainNodeCallbacksResult{}, nil
}

func (ta *truantActivities) triggerOnFactCheckDrainNodeCallback(ctx context.Context, args triggerOnFactCheckDrainNodeCallbacksArgs, callback *scriptrt.Entrypoint) error {
	wfArgs := callback.Args()
	wfArgs["node"] = args.Node
	wfArgs["drain_reason"] = args.DrainReason

	// Node ID is used in the workflow ID for deduplication across fact-check runs.
	prefix := fmt.Sprintf("%s_%s_%s", scriptrt.EntrypointTypeOnFactCheckDrainNode, callback.ScriptName(), callback.Name())
	wfID := fmt.Sprintf("%s-%s-%s", prefix, args.Node.ClusterID, args.Node.NodeID)

	req := core.WorkflowExecutionRequest{
		TaskQueue:    ta.taskQueue,
		ScriptName:   callback.ScriptName(),
		WorkflowName: callback.WorkflowName(),
		WorkflowID:   wfID,
		Args:         wfArgs,
		Options: []core.ExecuteWorkflowOption{
			core.WithClusterID(args.Node.ClusterID),
		},
	}

	_, err := ta.executeWorkflow(ctx, req)
	if err != nil {
		if errors.Is(err, core.ErrEntrypointDisabled) {
			// If the entrypoint is disabled, skip the callback.
			// we'll trigger it later, if it gets re-enabled
			return nil
		}

		if errors.Is(err, core.ErrMaxConcurrencyExceeded) {
			// If the workflow has reached max concurrency, skip the callback.
			// we'll trigger it later, if there is room
			return nil
		}

		if errors.Is(err, core.ErrCircuitBreakerOpen) {
			// If the circuit breaker is open, skip the callback.
			// we'll trigger it later, if the circuit breaker is closed
			return nil
		}

		if errors.Is(err, core.ErrWorkflowAlreadyExists) {
			// The previous tick's drain workflow for this node is still running (typically blocked
			// in slurm.wait_for_node_state because the node is still ALLOCATED). The deterministic
			// workflow ID is doing its job — skip and let the in-flight run finish.
			return nil
		}

		return fmt.Errorf("failed to trigger workflow execution: %w", err)
	}

	return nil
}

type (
	triggerOnFactCheckDrainDomainCallbacksArgs struct {
		ClusterID   string
		NodePattern string
		Nodes       []string
		DrainReason string
	}
	triggerOnFactCheckDrainDomainCallbacksResult struct{}
)

func (ta *truantActivities) triggerOnFactCheckDrainDomainCallbacks(ctx context.Context, args triggerOnFactCheckDrainDomainCallbacksArgs) (*triggerOnFactCheckDrainDomainCallbacksResult, error) {
	callbacks, err := ta.entrypoints.GetLatestEntrypoints(ctx, scriptrt.EntrypointTypeOnFactCheckDrainDomain)
	if err != nil {
		return nil, fmt.Errorf("failed to get on_fact_check_drain_domain callbacks: %w", err)
	}

	// See triggerOnFactCheckDrainNodeCallbacks: zero registered callbacks means the entrypoint
	// configuration is broken and must surface as a non-retryable failure rather than a silent
	// success that lies about which domains were drained.
	if len(callbacks) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			"no on_fact_check_drain_domain callbacks registered; verify the workflow script loaded and called truant.on_fact_check_drain_domain",
			"NoOnFactCheckDrainDomainCallbacksRegistered",
			nil,
		)
	}

	errs := make([]error, 0)
	for _, callback := range callbacks {
		if err := ta.triggerOnFactCheckDrainDomainCallback(ctx, args, callback); err != nil {
			errs = append(errs, fmt.Errorf("error in script %q and callback %q: %w", callback.ScriptName(), callback.Name(), err))
		}
	}

	if len(errs) > 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failed to trigger some on_fact_check_drain_domain callbacks: %v", errs),
			"FailedToTriggerSomeOnFactCheckDrainDomainCallbacks",
			nil,
		)
	}

	return &triggerOnFactCheckDrainDomainCallbacksResult{}, nil
}

func (ta *truantActivities) triggerOnFactCheckDrainDomainCallback(ctx context.Context, args triggerOnFactCheckDrainDomainCallbacksArgs, callback *scriptrt.Entrypoint) error {
	wfArgs := callback.Args()
	wfArgs["cluster_id"] = args.ClusterID
	wfArgs["node_pattern"] = args.NodePattern
	wfArgs["nodes"] = args.Nodes
	wfArgs["drain_reason"] = args.DrainReason

	// Node pattern is used in the workflow ID for deduplication across fact-check runs.
	prefix := fmt.Sprintf("%s_%s_%s", scriptrt.EntrypointTypeOnFactCheckDrainDomain, callback.ScriptName(), callback.Name())
	wfID := fmt.Sprintf("%s-%s-%s", prefix, args.ClusterID, args.NodePattern)

	req := core.WorkflowExecutionRequest{
		TaskQueue:    ta.taskQueue,
		ScriptName:   callback.ScriptName(),
		WorkflowName: callback.WorkflowName(),
		WorkflowID:   wfID,
		Args:         wfArgs,
		Options: []core.ExecuteWorkflowOption{
			core.WithClusterID(args.ClusterID),
		},
	}

	_, err := ta.executeWorkflow(ctx, req)
	if err != nil {
		if errors.Is(err, core.ErrEntrypointDisabled) {
			// If the entrypoint is disabled, skip the callback.
			// we'll trigger it later, if it gets re-enabled
			return nil
		}

		if errors.Is(err, core.ErrMaxConcurrencyExceeded) {
			// If the workflow has reached max concurrency, skip the callback.
			// we'll trigger it later, if there is room
			return nil
		}

		if errors.Is(err, core.ErrCircuitBreakerOpen) {
			// If the circuit breaker is open, skip the callback.
			// we'll trigger it later, if the circuit breaker is closed
			return nil
		}

		if errors.Is(err, core.ErrWorkflowAlreadyExists) {
			// The previous tick's drain-domain workflow for this block is still running. The
			// deterministic workflow ID is doing its job — skip and let the in-flight run finish.
			return nil
		}

		return fmt.Errorf("failed to trigger workflow execution: %w", err)
	}

	return nil
}

type getLatestFactCheckNodeResultArgs struct {
	ClusterID string
	Hostname  string
}

func (ta *truantActivities) GetLatestFactCheckNodeResult(ctx context.Context, args getLatestFactCheckNodeResultArgs) (*FactCheckRun, error) {
	url := ta.url.JoinPath("api/v0/fact-check/results", args.ClusterID, args.Hostname, "latest")

	ta.logger(ctx).Info("getting latest fact check node result", "url", url.String())

	req, err := http.NewRequestWithContext(ctx, "GET", url.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := ta.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to get latest fact check node result: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	} else if resp.StatusCode != http.StatusOK {
		bodyBytes, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, fmt.Errorf("failed to read response body: %w", readErr)
		}
		return nil, fmt.Errorf("failed to get latest fact check node result: %s: %s", resp.Status, string(bodyBytes))
	}

	var result FactCheckRun
	err = json.NewDecoder(resp.Body).Decode(&result)
	if err != nil {
		return nil, fmt.Errorf("failed to decode response body: %w", err)
	}

	return &result, nil
}
