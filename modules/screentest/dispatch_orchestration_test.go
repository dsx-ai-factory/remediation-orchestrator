// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"bytes"
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/tracker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func TestDispatchOrchestrationZeroNodesSkipsContractLookup(t *testing.T) {
	for _, test := range []struct {
		name  string
		nodes []string
	}{
		{name: "no candidate nodes"},
		{name: "all candidate nodes already locked", nodes: []string{"node-1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newDispatchOrchestrationFixture(t, test.nodes)
			fixture.lockedNodes = nil
			options := dispatchOrchestrationOptions()
			options.LaunchArgs = map[string]any{sharedresultstore.DispatchContractLaunchArg: "not JSON"}
			fixture.execute(options)
			if err := fixture.env.GetWorkflowError(); err != nil {
				t.Fatalf("zero-node orchestration failed: %v", err)
			}
			if len(fixture.phaseInputs) != 0 || !reflect.DeepEqual(fixture.events, []string{"lock"}) {
				t.Fatalf("zero-node run performed preflight or started a phase: inputs=%v, events=%v", fixture.phaseInputs, fixture.events)
			}
			if len(fixture.runCheckpoints) != 1 {
				t.Fatalf("checkpoints = %+v, want one terminal checkpoint", fixture.runCheckpoints)
			}
			if final := fixture.finalCheckpoint(t); final.Status == nil || *final.Status != ScreenTestRunStatusCompleted || final.CompletedAt == nil {
				t.Fatalf("final checkpoint = %+v, want completed zero-node run", final)
			}
		})
	}
}

func TestDispatchOrchestrationPreflightFailureDoesNotFailNodes(t *testing.T) {
	fixture := newDispatchOrchestrationFixture(t, []string{"node-1"})
	fixture.phaseError = newDispatchPreflightFailure(fmt.Errorf("dispatch targets do not match locked nodes"))
	fixture.execute(dispatchOrchestrationOptions())
	if err := fixture.env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "failed before validation") {
		t.Fatalf("orchestration error=%v; want dispatch preflight failure", err)
	}
	if !reflect.DeepEqual(fixture.releasedNodes, []string{"node-1"}) || len(fixture.phaseCheckpoints) != 1 || fixture.phaseCheckpoints[0].Status != ScreenTestRunStatusFailed {
		t.Fatalf("preflight failure leaked locks or missed failed phase: released=%v, checkpoints=%+v", fixture.releasedNodes, fixture.phaseCheckpoints)
	}
	final := fixture.finalCheckpoint(t)
	if final.Status == nil || *final.Status != ScreenTestRunStatusFailed || final.FailedNodeCount == nil || *final.FailedNodeCount != 0 {
		t.Fatalf("final checkpoint=%+v; want failed orchestration without failed nodes", final)
	}
	encoded, err := fixture.env.QueryWorkflow("tracker_state")
	if err != nil {
		t.Fatal(err)
	}
	var state TrackerStateQuery
	if err := encoded.Get(&state); err != nil {
		t.Fatal(err)
	}
	if len(state.Phases) != 1 || len(state.Phases[0].GroupFailures) != 0 {
		t.Fatalf("preflight failure changed group verdicts: %+v", state.Phases)
	}
	if node := state.NodeResults["node-1"]; node.FailureCount != 0 || node.Error != "" || node.PermanentFailureReason != "" {
		t.Fatalf("preflight failure introduced a node failure: %+v", node)
	}
}

func TestOrchestrationParentCancellationKeepsOrdinaryPhaseBookkeeping(t *testing.T) {
	fixture := newDispatchOrchestrationFixture(t, []string{"node-1"})
	fixture.waitForPhaseCancellation = true
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	var err error
	fixture.module.metrics, err = initMetrics(provider.Meter("cancellation-test"), "test-datacenter")
	if err != nil {
		t.Fatal(err)
	}
	canceledDuringPhase := false
	fixture.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if info.ActivityType.Name == "screentest/checkpoint_phase_run_start" && !canceledDuringPhase {
			canceledDuringPhase = true
			fixture.env.CancelWorkflow()
		}
	})
	fixture.execute(dispatchOrchestrationOptions())
	if !canceledDuringPhase || !fixture.parentContextCanceled || !temporal.IsCanceledError(fixture.env.GetWorkflowError()) {
		t.Fatalf("parent cancellation did not reach the active phase: triggered=%t, canceled=%t, error=%v", canceledDuringPhase, fixture.parentContextCanceled, fixture.env.GetWorkflowError())
	}
	if len(fixture.phaseCheckpoints) != 1 || fixture.phaseCheckpoints[0].Status != ScreenTestRunStatusCanceled {
		t.Fatalf("phase checkpoints = %+v, want canceled", fixture.phaseCheckpoints)
	}
	if final := fixture.finalCheckpoint(t); final.Status == nil || *final.Status != ScreenTestRunStatusCanceled {
		t.Fatalf("final checkpoint = %+v, want canceled", final)
	}
	encoded, err := fixture.env.QueryWorkflow("tracker_state")
	if err != nil {
		t.Fatal(err)
	}
	var state TrackerStateQuery
	if err := encoded.Get(&state); err != nil {
		t.Fatal(err)
	}
	if len(state.Phases) != 1 || len(state.Phases[0].Groups) != 1 {
		t.Fatalf("tracker phases = %+v, want one active phase and group", state.Phases)
	}
	phase := state.Phases[0]
	if phase.Groups[0].Status != tracker.GroupStatusFailed || len(phase.GroupFailures) != 1 || !strings.Contains(phase.GroupFailures[phase.Groups[0].ID], "canceled") {
		t.Fatalf("ordinary cancellation changed baseline FailGroup bookkeeping: %+v", phase)
	}
	if timing := state.PhaseTiming["1"]; timing == nil || timing.Status != "failed" {
		t.Fatalf("phase timing = %+v, want failed", timing)
	}
	metricCounts := collectDispatchOrchestrationMetricCounts(t, reader)
	wantMetricCounts := map[string]map[string]uint64{
		MetricScreenTestCount:                {metricStatusCancelled: 1},
		MetricScreenTestTotalDurationSeconds: {metricStatusCancelled: 1},
		MetricScreenTestPhaseDurationSeconds: {metricStatusFailed: 1},
	}
	if !reflect.DeepEqual(metricCounts, wantMetricCounts) {
		t.Fatalf("metric counts = %v, want %v", metricCounts, wantMetricCounts)
	}
	if !reflect.DeepEqual(fixture.releasedNodes, []string{"node-1"}) {
		t.Fatalf("released nodes = %v, want lock released after cancellation", fixture.releasedNodes)
	}
}

func collectDispatchOrchestrationMetricCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]map[string]uint64 {
	t.Helper()
	var metrics metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &metrics); err != nil {
		t.Fatal(err)
	}
	metricCounts := map[string]map[string]uint64{}
	for _, scope := range metrics.ScopeMetrics {
		for _, metric := range scope.Metrics {
			switch metric.Name {
			case MetricScreenTestCount:
				sum, ok := metric.Data.(metricdata.Sum[int64])
				if !ok {
					t.Fatalf("orchestration count metric has unexpected data type %T", metric.Data)
				}
				metricCounts[metric.Name] = map[string]uint64{}
				for _, point := range sum.DataPoints {
					status, _ := point.Attributes.Value("status")
					metricCounts[metric.Name][status.AsString()] += uint64(point.Value)
				}
			case MetricScreenTestTotalDurationSeconds, MetricScreenTestPhaseDurationSeconds:
				histogram, ok := metric.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("duration metric %s has unexpected data type %T", metric.Name, metric.Data)
				}
				metricCounts[metric.Name] = map[string]uint64{}
				for _, point := range histogram.DataPoints {
					status, _ := point.Attributes.Value("status")
					metricCounts[metric.Name][status.AsString()] += point.Count
				}
			}
		}
	}
	return metricCounts
}

type dispatchOrchestrationFixture struct {
	env                      *testsuite.TestWorkflowEnvironment
	logs                     *bytes.Buffer
	module                   *Module
	lockedNodes              []string
	mu                       sync.Mutex
	events                   []string
	releasedNodes            []string
	phaseInputs              []PhaseRunInput
	runCheckpoints           []checkpointScreentestRunArgs
	phaseCheckpoints         []checkpointPhaseRunUpdateArgs
	phaseError               error
	phaseResult              func(PhaseRunInput) PhaseRunResult
	waitForPhaseCancellation bool
	parentContextCanceled    bool
}

func newDispatchOrchestrationFixture(t *testing.T, nodes []string) *dispatchOrchestrationFixture {
	t.Helper()
	env, logs := newPublicationTestEnvironment(t)
	f := &dispatchOrchestrationFixture{env: env, logs: logs, module: newReplayModule(t), lockedNodes: nodes}
	registerDispatchOrchestrationActivity[insertOrchestrationTemporalRunArgs, insertOrchestrationTemporalRunResult](f.env, "insert_orchestration_temporal_run", nil)
	registerDispatchOrchestrationActivity[createRunRecordArgs, createRunRecordResult](f.env, "insert_run_in_db", nil)
	registerDispatchOrchestrationActivity[updateRunNodesArgs, updateRunNodesResult](f.env, "update_run_nodes", nil)
	registerDispatchOrchestrationActivity[UpdateScreenTestRunScriptIDArgs, UpdateScreenTestRunScriptIDResult](f.env, "update_screen_test_run_script_id", nil)
	registerDispatchOrchestrationActivity[history.RecordEventArgs, history.RecordEventResult](f.env, "record_event", nil)
	registerDispatchOrchestrationActivity[checkpointScreentestRunArgs, sendCompletionNotificationV2Result](f.env, "send_completion_notification_v2", nil)
	registerDispatchOrchestrationActivity[dispatchRunAnalysisArgs, dispatchRunAnalysisResult](f.env, "dispatch_run_analysis", nil)
	f.module.dispatchRunAnalysisFn = temporalutil.NewExecuteActivityFunc[dispatchRunAnalysisArgs, dispatchRunAnalysisResult]("screentest", "dispatch_run_analysis", nil, temporalutil.DefaultFastTimeout)
	registerDispatchOrchestrationActivity(f.env, "fetch_candidate_nodes", func(context.Context, fetchCandidateNodesArgs) (*fetchCandidateNodesResult, error) {
		return &fetchCandidateNodesResult{Nodes: nodes}, nil
	})
	registerDispatchOrchestrationActivity(f.env, "acquire_node_locks", func(_ context.Context, args AcquireNodeLocksArgs) (*AcquireNodeLocksResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.events = append(f.events, "lock")
		return &AcquireNodeLocksResult{LockedNodes: f.lockedNodes}, nil
	})
	registerDispatchOrchestrationActivity(f.env, "release_node_locks", func(_ context.Context, args ReleaseNodeLocksArgs) (*ReleaseNodeLocksResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.events = append(f.events, "release")
		f.releasedNodes = args.Nodes
		return &ReleaseNodeLocksResult{}, nil
	})
	registerDispatchOrchestrationActivity(f.env, "checkpoint_screentest_run", func(_ context.Context, args checkpointScreentestRunArgs) (*checkpointScreentestRunResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.runCheckpoints = append(f.runCheckpoints, args)
		return &checkpointScreentestRunResult{}, nil
	})
	registerDispatchOrchestrationActivity(f.env, "checkpoint_phase_run_start", func(context.Context, checkpointPhaseRunStartArgs) (*checkpointPhaseRunStartResult, error) {
		return &checkpointPhaseRunStartResult{PhaseID: 1}, nil
	})
	registerDispatchOrchestrationActivity(f.env, "checkpoint_phase_run_update", func(_ context.Context, args checkpointPhaseRunUpdateArgs) (*checkpointPhaseRunUpdateResult, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.phaseCheckpoints = append(f.phaseCheckpoints, args)
		return &checkpointPhaseRunUpdateResult{}, nil
	})
	f.env.RegisterWorkflowWithOptions(func(ctx workflow.Context, input PhaseRunInput) (PhaseRunResult, error) {
		f.mu.Lock()
		f.events = append(f.events, "phase")
		f.phaseInputs = append(f.phaseInputs, input)
		f.mu.Unlock()
		if f.waitForPhaseCancellation {
			return PhaseRunResult{}, workflow.Await(ctx, func() bool { return false })
		}
		if f.phaseError != nil {
			return PhaseRunResult{}, f.phaseError
		}
		if f.phaseResult != nil {
			return f.phaseResult(input), nil
		}
		result := PhaseRunResult{Results: make(map[string]GroupResults)}
		for _, group := range input.Groups {
			nodeResults := make(map[string]tracker.NodeResult)
			for _, node := range group.Nodes {
				nodeResults[node] = tracker.NodeResult{Passed: true}
			}
			result.Results[group.ID] = GroupResults{GroupID: group.ID, NodeResults: nodeResults}
		}
		return result, nil
	}, workflow.RegisterOptions{Name: ScreenTestPhaseWorkflowName})
	return f
}

func (f *dispatchOrchestrationFixture) execute(options ScreenTestOptions) {
	f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
		err := ScreenTestOrchestrationWorkflow_v3(ctx, f.module, options)
		f.parentContextCanceled = ctx.Err() != nil
		return err
	})
}

func (f *dispatchOrchestrationFixture) finalCheckpoint(t *testing.T) checkpointScreentestRunArgs {
	t.Helper()
	for i := len(f.runCheckpoints) - 1; i >= 0; i-- {
		if f.runCheckpoints[i].Status != nil {
			return f.runCheckpoints[i]
		}
	}
	t.Fatal("orchestration did not persist a terminal checkpoint")
	return checkpointScreentestRunArgs{}
}

func dispatchOrchestrationOptions() ScreenTestOptions {
	scriptID := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	return ScreenTestOptions{
		ScriptName: "validator.star", EntrypointName: createEntrypointName("validate"), ScriptID: &scriptID,
		FixedPhaseConfigs: []FixedPhaseConfig{{PhaseName: "example", PhaseType: fixedPhaseTypeSingle}},
		NodeLockMode:      NodeLockAllOrNothing,
	}
}

func registerDispatchOrchestrationActivity[I, O any](env *testsuite.TestWorkflowEnvironment, name string, fn func(context.Context, I) (*O, error)) {
	if fn == nil {
		fn = func(context.Context, I) (*O, error) { return new(O), nil }
	}
	env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: "screentest/" + name})
}
