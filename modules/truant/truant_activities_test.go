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
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"
)

type fakeEntrypointProvider struct {
	entrypoints []*scriptrt.Entrypoint
	err         error
}

func (f *fakeEntrypointProvider) GetLatestEntrypoints(ctx context.Context, et scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.entrypoints, nil
}

type executeCall struct {
	req core.WorkflowExecutionRequest
}

type fakeExecutor struct {
	calls []executeCall
	err   error
}

func (f *fakeExecutor) execute(ctx context.Context, req core.WorkflowExecutionRequest) (client.WorkflowRun, error) {
	f.calls = append(f.calls, executeCall{req: req})
	return nil, f.err
}

func newTestNodeEntrypoint(t *testing.T, callbackName string) *scriptrt.Entrypoint {
	t.Helper()
	return scriptrt.NewTestEntrypoint(callbackName, scriptrt.EntrypointTypeOnFactCheckDrainNode, uuid.New(), "my_script")
}

func newTestDomainEntrypoint(t *testing.T, callbackName string) *scriptrt.Entrypoint {
	t.Helper()
	return scriptrt.NewTestEntrypoint(callbackName, scriptrt.EntrypointTypeOnFactCheckDrainDomain, uuid.New(), "my_script")
}

func TestTriggerOnFactCheckDrainNodeCallbacks_FiresAllRegistered(t *testing.T) {
	provider := &fakeEntrypointProvider{
		entrypoints: []*scriptrt.Entrypoint{
			newTestNodeEntrypoint(t, "cb1"),
			newTestNodeEntrypoint(t, "cb2"),
		},
	}
	exec := &fakeExecutor{}
	ta := &truantActivities{
		entrypoints:     provider,
		taskQueue:       "tq",
		executeWorkflow: exec.execute,
	}

	_, err := ta.triggerOnFactCheckDrainNodeCallbacks(context.Background(), triggerOnFactCheckDrainNodeCallbacksArgs{
		Node:        &slurm.Node{ClusterID: "cluster1", NodeID: "node1"},
		DrainReason: "[FACT] bad gpu",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(exec.calls) != 2 {
		t.Fatalf("expected 2 workflow executions, got %d", len(exec.calls))
	}
	expectedIDs := map[string]bool{
		"on_fact_check_drain_node_my_script_cb1-cluster1-node1": false,
		"on_fact_check_drain_node_my_script_cb2-cluster1-node1": false,
	}
	for _, c := range exec.calls {
		if _, ok := expectedIDs[c.req.WorkflowID]; !ok {
			t.Errorf("unexpected workflow ID: %s", c.req.WorkflowID)
			continue
		}
		expectedIDs[c.req.WorkflowID] = true
		assert.Equal(t, "tq", c.req.TaskQueue)
		assert.Equal(t, "[FACT] bad gpu", c.req.Args["drain_reason"])
		assert.NotNil(t, c.req.Args["node"])
	}
	for id, seen := range expectedIDs {
		if !seen {
			t.Errorf("expected workflow ID %s to be invoked", id)
		}
	}
}

func TestTriggerOnFactCheckDrainNodeCallback_SwallowsKnownErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "entrypoint disabled", err: core.ErrEntrypointDisabled},
		{name: "max concurrency exceeded", err: core.ErrMaxConcurrencyExceeded},
		{name: "circuit breaker open", err: core.ErrCircuitBreakerOpen},
		// AlreadyExists is the dedup happy path: the previous tick's drain workflow is still
		// running (e.g. waiting for the node to leave ALLOCATED). Skipping is correct; surfacing
		// it as a dispatch error would fail the parent workflow on every cron tick during a
		// long-running drain.
		{name: "workflow already exists", err: core.ErrWorkflowAlreadyExists},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exec := &fakeExecutor{err: fmt.Errorf("wrapped: %w", tc.err)}
			ta := &truantActivities{taskQueue: "tq", executeWorkflow: exec.execute}
			err := ta.triggerOnFactCheckDrainNodeCallback(
				context.Background(),
				triggerOnFactCheckDrainNodeCallbacksArgs{
					Node:        &slurm.Node{ClusterID: "cluster1", NodeID: "node1"},
					DrainReason: "r",
				},
				newTestNodeEntrypoint(t, "cb"),
			)
			if err != nil {
				t.Errorf("expected error to be swallowed, got: %v", err)
			}
		})
	}
}

func TestTriggerOnFactCheckDrainNodeCallback_PropagatesUnknownErrors(t *testing.T) {
	exec := &fakeExecutor{err: errors.New("boom")}
	ta := &truantActivities{taskQueue: "tq", executeWorkflow: exec.execute}
	err := ta.triggerOnFactCheckDrainNodeCallback(
		context.Background(),
		triggerOnFactCheckDrainNodeCallbacksArgs{
			Node:        &slurm.Node{ClusterID: "cluster1", NodeID: "node1"},
			DrainReason: "r",
		},
		newTestNodeEntrypoint(t, "cb"),
	)
	if err == nil {
		t.Fatal("expected error to be propagated")
	}
	assert.Contains(t, err.Error(), "failed to trigger workflow execution")
}

func TestTriggerOnFactCheckDrainDomainCallbacks_FiresAllRegisteredWithCorrectID(t *testing.T) {
	provider := &fakeEntrypointProvider{
		entrypoints: []*scriptrt.Entrypoint{newTestDomainEntrypoint(t, "cb1")},
	}
	exec := &fakeExecutor{}
	ta := &truantActivities{
		entrypoints:     provider,
		taskQueue:       "tq",
		executeWorkflow: exec.execute,
	}

	_, err := ta.triggerOnFactCheckDrainDomainCallbacks(context.Background(), triggerOnFactCheckDrainDomainCallbacksArgs{
		ClusterID:   "cluster1",
		NodePattern: "nvl72D008-T[01-08]",
		Nodes:       []string{"nvl72D008-T01", "nvl72D008-T02"},
		DrainReason: "[FACT] bad block",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(exec.calls) != 1 {
		t.Fatalf("expected 1 workflow execution, got %d", len(exec.calls))
	}
	assert.Equal(t, "on_fact_check_drain_domain_my_script_cb1-cluster1-nvl72D008-T[01-08]", exec.calls[0].req.WorkflowID)
	assert.Equal(t, "cluster1", exec.calls[0].req.Args["cluster_id"])
	assert.Equal(t, "nvl72D008-T[01-08]", exec.calls[0].req.Args["node_pattern"])
	gotNodes, ok := exec.calls[0].req.Args["nodes"].([]string)
	if !ok {
		t.Fatalf("expected nodes arg to be []string, got %T", exec.calls[0].req.Args["nodes"])
	}
	if !slices.Equal(gotNodes, []string{"nvl72D008-T01", "nvl72D008-T02"}) {
		t.Errorf("expected nodes %v, got %v", []string{"nvl72D008-T01", "nvl72D008-T02"}, gotNodes)
	}
	assert.Equal(t, "[FACT] bad block", exec.calls[0].req.Args["drain_reason"])
}

func TestTriggerOnFactCheckDrainDomainCallback_SwallowsKnownErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
	}{
		{name: "entrypoint disabled", err: core.ErrEntrypointDisabled},
		{name: "max concurrency exceeded", err: core.ErrMaxConcurrencyExceeded},
		{name: "circuit breaker open", err: core.ErrCircuitBreakerOpen},
		// See node-callback test: dedup of a still-running domain drain must be swallowed.
		{name: "workflow already exists", err: core.ErrWorkflowAlreadyExists},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exec := &fakeExecutor{err: fmt.Errorf("wrapped: %w", tc.err)}
			ta := &truantActivities{taskQueue: "tq", executeWorkflow: exec.execute}
			err := ta.triggerOnFactCheckDrainDomainCallback(
				context.Background(),
				triggerOnFactCheckDrainDomainCallbacksArgs{ClusterID: "cluster1", NodePattern: "p", DrainReason: "r"},
				newTestDomainEntrypoint(t, "cb"),
			)
			if err != nil {
				t.Errorf("expected error to be swallowed, got: %v", err)
			}
		})
	}
}

func TestTriggerOnFactCheckDrainDomainCallback_PropagatesUnknownErrors(t *testing.T) {
	exec := &fakeExecutor{err: errors.New("boom")}
	ta := &truantActivities{taskQueue: "tq", executeWorkflow: exec.execute}
	err := ta.triggerOnFactCheckDrainDomainCallback(
		context.Background(),
		triggerOnFactCheckDrainDomainCallbacksArgs{ClusterID: "cluster1", NodePattern: "p", DrainReason: "r"},
		newTestDomainEntrypoint(t, "cb"),
	)
	if err == nil {
		t.Fatal("expected error to be propagated")
	}
	assert.Contains(t, err.Error(), "failed to trigger workflow execution")
}

func TestTriggerOnFactCheckDrainNodeCallbacks_PropagatesProviderError(t *testing.T) {
	provider := &fakeEntrypointProvider{err: errors.New("store down")}
	ta := &truantActivities{entrypoints: provider, taskQueue: "tq", executeWorkflow: (&fakeExecutor{}).execute}
	_, err := ta.triggerOnFactCheckDrainNodeCallbacks(context.Background(), triggerOnFactCheckDrainNodeCallbacksArgs{
		Node:        &slurm.Node{ClusterID: "cluster1", NodeID: "node1"},
		DrainReason: "r",
	})
	if err == nil {
		t.Fatal("expected error to be propagated")
	}
	assert.Contains(t, err.Error(), "failed to get on_fact_check_drain_node callbacks")
}

func TestTriggerOnFactCheckDrainDomainCallbacks_PropagatesProviderError(t *testing.T) {
	provider := &fakeEntrypointProvider{err: errors.New("store down")}
	ta := &truantActivities{entrypoints: provider, taskQueue: "tq", executeWorkflow: (&fakeExecutor{}).execute}
	_, err := ta.triggerOnFactCheckDrainDomainCallbacks(context.Background(), triggerOnFactCheckDrainDomainCallbacksArgs{
		ClusterID: "cluster1", NodePattern: "p", DrainReason: "r",
	})
	if err == nil {
		t.Fatal("expected error to be propagated")
	}
	assert.Contains(t, err.Error(), "failed to get on_fact_check_drain_domain callbacks")
}

func TestTriggerOnFactCheckDrainNodeCallbacks_AggregatesInnerErrors(t *testing.T) {
	provider := &fakeEntrypointProvider{
		entrypoints: []*scriptrt.Entrypoint{
			newTestNodeEntrypoint(t, "cb1"),
			newTestNodeEntrypoint(t, "cb2"),
		},
	}
	// Non-swallowable error — each callback will surface it, outer activity aggregates.
	exec := &fakeExecutor{err: errors.New("boom")}
	ta := &truantActivities{entrypoints: provider, taskQueue: "tq", executeWorkflow: exec.execute}

	_, err := ta.triggerOnFactCheckDrainNodeCallbacks(context.Background(), triggerOnFactCheckDrainNodeCallbacksArgs{
		Node:        &slurm.Node{ClusterID: "cluster1", NodeID: "node1"},
		DrainReason: "r",
	})
	if err == nil {
		t.Fatal("expected aggregated error")
	}
	assert.Contains(t, err.Error(), "failed to trigger some on_fact_check_drain_node callbacks")
	assert.Contains(t, err.Error(), "cb1")
	assert.Contains(t, err.Error(), "cb2")
}

func TestTriggerOnFactCheckDrainDomainCallbacks_AggregatesInnerErrors(t *testing.T) {
	provider := &fakeEntrypointProvider{
		entrypoints: []*scriptrt.Entrypoint{
			newTestDomainEntrypoint(t, "cb1"),
			newTestDomainEntrypoint(t, "cb2"),
		},
	}
	exec := &fakeExecutor{err: errors.New("boom")}
	ta := &truantActivities{entrypoints: provider, taskQueue: "tq", executeWorkflow: exec.execute}

	_, err := ta.triggerOnFactCheckDrainDomainCallbacks(context.Background(), triggerOnFactCheckDrainDomainCallbacksArgs{
		ClusterID: "cluster1", NodePattern: "p", DrainReason: "r",
	})
	if err == nil {
		t.Fatal("expected aggregated error")
	}
	assert.Contains(t, err.Error(), "failed to trigger some on_fact_check_drain_domain callbacks")
	assert.Contains(t, err.Error(), "cb1")
	assert.Contains(t, err.Error(), "cb2")
}

// Zero registered callbacks must fail non-retryably so the action handler can record a
// misloaded fact_check.star in the fact-check error metric instead of reporting a drain.
func TestTriggerOnFactCheckDrainNodeCallbacks_NoCallbacksFailsNonRetryably(t *testing.T) {
	provider := &fakeEntrypointProvider{entrypoints: nil}
	ta := &truantActivities{entrypoints: provider, taskQueue: "tq", executeWorkflow: (&fakeExecutor{}).execute}

	_, err := ta.triggerOnFactCheckDrainNodeCallbacks(context.Background(), triggerOnFactCheckDrainNodeCallbacksArgs{
		Node:        &slurm.Node{ClusterID: "cluster1", NodeID: "node1"},
		DrainReason: "r",
	})
	if err == nil {
		t.Fatal("expected error when no callbacks are registered")
	}
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
	}
	if !appErr.NonRetryable() {
		t.Errorf("expected non-retryable error, got retryable: %v", err)
	}
	assert.Equal(t, "NoOnFactCheckDrainNodeCallbacksRegistered", appErr.Type())
}

func TestTriggerOnFactCheckDrainDomainCallbacks_NoCallbacksFailsNonRetryably(t *testing.T) {
	provider := &fakeEntrypointProvider{entrypoints: nil}
	ta := &truantActivities{entrypoints: provider, taskQueue: "tq", executeWorkflow: (&fakeExecutor{}).execute}

	_, err := ta.triggerOnFactCheckDrainDomainCallbacks(context.Background(), triggerOnFactCheckDrainDomainCallbacksArgs{
		ClusterID: "cluster1", NodePattern: "p", DrainReason: "r",
	})
	if err == nil {
		t.Fatal("expected error when no callbacks are registered")
	}
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		t.Fatalf("expected *temporal.ApplicationError, got %T: %v", err, err)
	}
	if !appErr.NonRetryable() {
		t.Errorf("expected non-retryable error, got retryable: %v", err)
	}
	assert.Equal(t, "NoOnFactCheckDrainDomainCallbacksRegistered", appErr.Type())
}
