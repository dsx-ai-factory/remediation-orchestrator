// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the pipeline read methods: status semantics pinning, projection
// passthrough, and lock reporting
package screentest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

// pipelineReadRegistry satisfies NodeRegistryProvider with a fixed
// hostname-to-identity mapping; only the status resolver's read is real
type pipelineReadRegistry struct {
	nodes map[string]string
	// calls counts ListNodesWithFilters invocations, for zero-registry-call pins
	calls int
	// lastArgs captures the most recent call's filter, for filter-parity pins
	lastArgs noderegistry.ListNodesWithFiltersArgs
}

func (r *pipelineReadRegistry) ListNodesWithFilters(_ workflow.Context, args noderegistry.ListNodesWithFiltersArgs) (*noderegistry.ListNodesWithFiltersResult, error) {
	r.calls++
	r.lastArgs = args
	result := &noderegistry.ListNodesWithFiltersResult{}
	for _, hostname := range args.ExactHostnamesFilter {
		if id, ok := r.nodes[hostname]; ok {
			result.Nodes = append(result.Nodes, &noderegistry.DatacenterNode{Hostname: hostname, DatacenterNodeID: id})
		}
	}
	return result, nil
}

func (r *pipelineReadRegistry) ListNodesWithFiltersCtx(context.Context, noderegistry.ListNodesWithFiltersArgs) (*noderegistry.ListNodesWithFiltersResult, error) {
	return nil, errors.New("not used")
}

func (r *pipelineReadRegistry) ListCategoryNamesCtx(context.Context) ([]string, error) {
	return nil, errors.New("not used")
}

func (r *pipelineReadRegistry) GetNodeByHostnameCtx(context.Context, string, string) (*noderegistry.DatacenterNode, error) {
	return nil, errors.New("not used")
}

func (r *pipelineReadRegistry) WaitForNodeRegistryUpdate(workflow.Context) error {
	return errors.New("not used")
}

// GetPipelineTestStatuses takes already-resolved datacenter_node_ids and
// must make no registry call of its own to re-resolve them
func TestGetPipelineTestStatusesMakesZeroRegistryCalls(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	registry := &pipelineReadRegistry{nodes: map[string]string{"n1": "d1", "n2": "d2"}}
	m := &Module{
		nodeRegistryProvider: registry,
		getScreenTestStatusesByDatacenterNodeIDsFn: temporalutil.NewExecuteActivityFunc[history.GetScreenTestStatusesByDatacenterNodeIDsArgs, history.GetScreenTestStatusesByDatacenterNodeIDsResult](
			"screentest", "get_screen_test_statuses_by_datacenter_node_ids", nil, temporalutil.DefaultFastTimeout),
	}
	var captured history.GetScreenTestStatusesByDatacenterNodeIDsArgs
	env.RegisterActivityWithOptions(
		func(_ context.Context, args history.GetScreenTestStatusesByDatacenterNodeIDsArgs) (*history.GetScreenTestStatusesByDatacenterNodeIDsResult, error) {
			captured = args
			return &history.GetScreenTestStatusesByDatacenterNodeIDsResult{Statuses: map[string]*history.NodeScreenTestStatus{
				"d1": {
					DatacenterNodeID: "d1", EventType: history.EventTypeFailed, OccurredAt: time.Unix(200, 0), NumberOfRuns: 2,
					NumberOfRunsByEventType: map[string]int{string(history.EventTypeFailed): 2},
				},
			}}, nil
		},
		activity.RegisterOptions{Name: "screentest/get_screen_test_statuses_by_datacenter_node_ids"},
	)

	var result *pipeline.GetPipelineTestStatusesResult
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		result, err = m.GetPipelineTestStatuses(ctx, pipeline.GetPipelineTestStatusesArgs{
			ScriptName:        "st",
			WorkflowName:      "mnst",
			DatacenterNodeIDs: []string{"d1", "d2"},
			Tags:              []string{"e2e"},
			PhaseName:         "smoke",
			Scope:             pipeline.PipelineScope{ScriptName: "pipe", EntrypointName: "touchless"},
			Lookback:          time.Hour,
			ApplyResets:       true,
		})
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("GetPipelineTestStatuses: %v", err)
	}

	// read policy is the caller's: whatever it states reaches the activity
	if captured.Lookback != time.Hour || !captured.ApplyResets {
		t.Errorf("read args = %+v, want the caller's lookback and resets relayed", captured)
	}
	if captured.PipelineScriptName != "pipe" || captured.PipelineEntrypointName != "touchless" {
		t.Errorf("read args = %+v, want the pipeline scope keying the reset epochs", captured)
	}
	if !slices.Equal(captured.Tags, []string{"e2e"}) || captured.PhaseName != "smoke" {
		t.Errorf("read args = %+v, want pipeline tags and phase name relayed separately", captured)
	}
	if registry.calls != 0 {
		t.Errorf("registry calls = %d, want zero: the caller already resolved every identity", registry.calls)
	}
	if len(result.Statuses) != 1 {
		t.Fatalf("statuses = %+v, want d1 only: d2 has no recorded history", result.Statuses)
	}
	got := result.Statuses[0]
	if got.DatacenterNodeID != "d1" || got.EventType != "FAILED" || got.NumberOfRuns != 2 || got.NumberOfRunsByEventType["FAILED"] != 2 {
		t.Errorf("d1 = %+v, want the newest event with the full attempt counts", got)
	}
}

func TestGetTestRunParticipantsRelaysPhaseName(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	m := &Module{
		getRunParticipantsFn: temporalutil.NewExecuteActivityFunc[history.GetRunParticipantsArgs, history.GetRunParticipantsResult](
			"screentest", "get_run_participants", nil, temporalutil.DefaultFastTimeout),
	}
	var captured history.GetRunParticipantsArgs
	env.RegisterActivityWithOptions(
		func(_ context.Context, args history.GetRunParticipantsArgs) (*history.GetRunParticipantsResult, error) {
			captured = args
			return &history.GetRunParticipantsResult{}, nil
		},
		activity.RegisterOptions{Name: "screentest/get_run_participants"},
	)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := m.GetTestRunParticipants(ctx, pipeline.GetPipelineRunParticipantsArgs{
			ScriptName: "dispatch.star", WorkflowName: "dispatch",
			Tags: []string{"e2e"}, PhaseName: "smoke",
			Scope: pipeline.PipelineScope{ScriptName: "pipe", EntrypointName: "touchless"},
		})
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("GetTestRunParticipants: %v", err)
	}
	if captured.ScriptName != "dispatch.star" || captured.WorkflowName != createEntrypointName("dispatch") ||
		captured.PipelineScriptName != "pipe" || captured.PipelineEntrypointName != "touchless" ||
		!slices.Equal(captured.Tags, []string{"e2e"}) || captured.PhaseName != "smoke" {
		t.Errorf("activity args = %+v, want normalized test identity, pipeline scope and exact phase name", captured)
	}
}

func TestGetPipelineTestStatusesRefusesMissingScope(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	m := &Module{}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := m.GetPipelineTestStatuses(ctx, pipeline.GetPipelineTestStatusesArgs{
			ScriptName: "st", WorkflowName: "w", DatacenterNodeIDs: []string{"d1"}, ApplyResets: true,
		})
		return err
	})
	if env.GetWorkflowError() == nil {
		t.Error("a scopeless read was accepted; resets would key to nothing")
	}
}

// every hostname-to-id resolve in this codebase must read the same
// registry rows, or two paths resolving the same hostname could disagree
// on its id within one tick
func TestGetStatusByHostnameV2CompactUsesSameRegistryFilterAsTouchlessLookup(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	registry := &pipelineReadRegistry{nodes: map[string]string{"n1": "d1"}}
	m := &Module{
		nodeRegistryProvider: registry,
		getScreenTestStatusesByDatacenterNodeIDsFn: temporalutil.NewExecuteActivityFunc[history.GetScreenTestStatusesByDatacenterNodeIDsArgs, history.GetScreenTestStatusesByDatacenterNodeIDsResult](
			"screentest", "get_screen_test_statuses_by_datacenter_node_ids", nil, temporalutil.DefaultFastTimeout),
	}
	env.RegisterActivityWithOptions(
		func(_ context.Context, _ history.GetScreenTestStatusesByDatacenterNodeIDsArgs) (*history.GetScreenTestStatusesByDatacenterNodeIDsResult, error) {
			return &history.GetScreenTestStatusesByDatacenterNodeIDsResult{Statuses: map[string]*history.NodeScreenTestStatus{}}, nil
		},
		activity.RegisterOptions{Name: "screentest/get_screen_test_statuses_by_datacenter_node_ids"},
	)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := m.getStatusByHostnameV2Compact(ctx, "st", "mnst", []string{"n1"}, nil, 0, true, "pipe", "touchless", nil, "")
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("getStatusByHostnameV2Compact: %v", err)
	}
	if registry.calls != 1 {
		t.Fatalf("registry calls = %d, want exactly 1", registry.calls)
	}
	// a stale mapping must read as unregistered, never resolve to a departed node
	if registry.lastArgs.SyncStatus != noderegistry.SyncStatusCurrent {
		t.Errorf("sync status filter = %v, want %v", registry.lastArgs.SyncStatus, noderegistry.SyncStatusCurrent)
	}
}

func TestGetNodeLastTransitionsWraps(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	m := &Module{
		getNodeLastTransitionsFn: temporalutil.NewExecuteActivityFunc[pipeline.GetNodeLastTransitionsArgs, pipeline.GetNodeLastTransitionsResult](
			"screentest", "get_node_last_transitions", nil, temporalutil.DefaultFastTimeout),
	}
	env.RegisterActivityWithOptions(
		func(_ context.Context, args pipeline.GetNodeLastTransitionsArgs) (*pipeline.GetNodeLastTransitionsResult, error) {
			return &pipeline.GetNodeLastTransitionsResult{Transitions: []pipeline.NodeLastTransition{
				{DatacenterNodeID: args.DatacenterNodeIDs[0], TransitionType: pipeline.NodeTransitionPhaseFailed},
			}}, nil
		},
		activity.RegisterOptions{Name: "screentest/get_node_last_transitions"},
	)

	var result *pipeline.GetNodeLastTransitionsResult
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		result, err = m.GetNodeLastTransitions(ctx, pipeline.GetNodeLastTransitionsArgs{
			Scope:             pipeline.PipelineScope{ScriptName: "pipe", EntrypointName: "touchless"},
			DatacenterNodeIDs: []string{"d1"},
		})
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("GetNodeLastTransitions: %v", err)
	}
	if len(result.Transitions) != 1 || result.Transitions[0].DatacenterNodeID != "d1" {
		t.Errorf("transitions = %+v, want the activity's rows returned", result.Transitions)
	}
}

func TestGetLockedNodesReportsHoldersInRequestOrder(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	m := &Module{
		listLockedNodesFn: temporalutil.NewExecuteActivityFunc[ListLockedNodesArgs, ListLockedNodesResult](
			"screentest", "list_locked_nodes", nil, temporalutil.DefaultFastTimeout),
	}
	env.RegisterActivityWithOptions(
		func(_ context.Context, _ ListLockedNodesArgs) (*ListLockedNodesResult, error) {
			return &ListLockedNodesResult{LockedNodes: []LockedNodeInfo{
				{Hostname: "n3", WorkflowID: "wf-3", RunID: "run-3"},
				{Hostname: "n1", WorkflowID: "wf-1", RunID: "run-1"},
			}}, nil
		},
		activity.RegisterOptions{Name: "screentest/list_locked_nodes"},
	)

	var locks []pipeline.PipelineNodeLock
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		locks, err = m.GetLockedNodes(ctx, []string{"n1", "n2", "n3"})
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("GetLockedNodes: %v", err)
	}
	if len(locks) != 2 || locks[0].Hostname != "n1" || locks[1].Hostname != "n3" {
		t.Errorf("locks = %+v, want the two holders in request order, unlocked n2 absent", locks)
	}
	if locks[0].WorkflowID != "wf-1" || locks[0].RunID != "run-1" {
		t.Errorf("n1 lock = %+v, want its holder identity", locks[0])
	}
}
