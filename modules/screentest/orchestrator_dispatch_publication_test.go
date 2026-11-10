// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"

	httpmodule "github.com/dsx-ai-factory/remediation-orchestrator/modules/http"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/tracker"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
)

const dispatchPublicationFailureReason = "validator found a failed node"

type dispatchPublicationObservation struct {
	started          bool
	prepareArgs      []prepareDispatchRecordArgs
	state            TrackerStateQuery
	queryErr         error
	phaseCheckpoints []checkpointPhaseRunUpdateArgs
	runCheckpoints   []checkpointScreentestRunArgs
}

func TestOrchestrationPublishesDispatchResultAfterSettlingPhase(t *testing.T) {
	poster := &publicationTestPoster{}
	fixture, reader := newDispatchPublicationFixture(t, true, poster)
	recorded := *publicationTestConfig()
	recorded.BaseURL = "https://recorded.example.com?tenant=original"
	fixture.phaseResult = func(input PhaseRunInput) PhaseRunResult {
		return dispatchPublicationPhaseResult(input, true, &dispatchResultPublication{Dispatch: testValidatedDispatch(), Config: recorded})
	}
	observation := observeDispatchPublication(fixture, false)
	fixture.execute(dispatchPublicationOptions(t))
	assertDispatchPublicationFinished(t, fixture, reader, true, false)
	assertDispatchPublicationStartedAfterCheckpoint(t, observation, true)
	if !reflect.DeepEqual(poster.calls, []string{routes.RecordsPath}) || !reflect.DeepEqual(poster.urls, []string{"https://recorded.example.com" + routes.RecordsPath + "?tenant=original"}) {
		t.Fatalf("record publication used a different destination: paths=%v, URLs=%v", poster.calls, poster.urls)
	}
	if len(observation.prepareArgs) != 1 || observation.prepareArgs[0].Dispatch != testValidatedDispatch() || !reflect.DeepEqual(observation.prepareArgs[0].ResultRecord, publicationTestDocuments().Record) {
		t.Fatalf("record preparation lost the dispatch or file reference: %+v", observation.prepareArgs)
	}
}

func TestOrchestrationResultUploadFailuresPreserveSettledVerdict(t *testing.T) {
	for _, failure := range []struct {
		name   string
		status int
		err    error
		passed bool
	}{
		{name: "rejected", status: http.StatusForbidden, passed: true},
		{name: "service unavailable", status: http.StatusServiceUnavailable},
		{name: "upload timeout", err: temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, temporal.NewCanceledError("earlier attempt")), passed: true},
		{name: "upload-only cancellation", err: temporal.NewCanceledErrorWithOptions(temporal.CanceledErrorOptions{Cause: temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, nil)})},
	} {
		t.Run(failure.name, func(t *testing.T) {
			poster := &publicationTestPoster{err: failure.err}
			if failure.status != 0 {
				poster.responses = map[string]httpmodule.Response{routes.RecordsPath: {StatusCode: failure.status}}
			}
			fixture, reader := newDispatchPublicationFixture(t, failure.passed, poster)
			fixture.execute(dispatchPublicationOptions(t))
			assertDispatchPublicationFinished(t, fixture, reader, failure.passed, false)
			if len(poster.calls) == 0 {
				t.Fatal("test did not exercise a result upload failure")
			}
			if !strings.Contains(fixture.logs.String(), `level=WARN msg="failed to publish completed dispatch"`) {
				t.Fatalf("result upload failure did not produce a local warning: %s", fixture.logs.String())
			}
			for _, path := range poster.calls {
				if path != routes.RecordsPath {
					t.Fatalf("result upload scheduled unexpected endpoint %q", path)
				}
			}
		})
	}
}

func TestOrchestrationCancellationDuringResultUploadPreservesSettledPhase(t *testing.T) {
	for _, passed := range []bool{true, false} {
		t.Run(fmt.Sprintf("passed=%t", passed), func(t *testing.T) {
			fixture, reader := newDispatchPublicationFixture(t, passed, &publicationTestPoster{})
			observation := observeDispatchPublication(fixture, true)
			fixture.execute(dispatchPublicationOptions(t))
			assertDispatchPublicationFinished(t, fixture, reader, passed, true)
			assertDispatchPublicationStartedAfterCheckpoint(t, observation, passed)
			state := dispatchPublicationTrackerState(t, fixture)
			if !reflect.DeepEqual(state.Phases, observation.state.Phases) || !reflect.DeepEqual(state.NodeResults, observation.state.NodeResults) || !reflect.DeepEqual(state.PhaseTiming, observation.state.PhaseTiming) {
				t.Fatalf("workflow cancellation changed settled phase state: before=%+v, after=%+v", observation.state, state)
			}
		})
	}
}

func TestOrchestrationOrdinaryPhaseDoesNotPublishResultFile(t *testing.T) {
	poster := &publicationTestPoster{}
	fixture, reader := newDispatchPublicationFixture(t, true, poster)
	fixture.phaseResult = func(input PhaseRunInput) PhaseRunResult {
		return dispatchPublicationPhaseResult(input, true, nil)
	}
	observation := observeDispatchPublication(fixture, false)
	fixture.execute(dispatchOrchestrationOptions())
	assertDispatchPublicationFinished(t, fixture, reader, true, false)
	if observation.started || len(observation.prepareArgs) != 0 || len(poster.calls) != 0 {
		t.Fatalf("ordinary phase published its result file: preparation=%+v, requests=%v", observation.prepareArgs, poster.calls)
	}
}

func newDispatchPublicationFixture(t *testing.T, passed bool, poster *publicationTestPoster) (*dispatchOrchestrationFixture, *sdkmetric.ManualReader) {
	t.Helper()
	fixture := newDispatchOrchestrationFixture(t, []string{"node-1"})
	configurePublicationTestModule(t, fixture.env, fixture.module, poster)
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	var err error
	fixture.module.metrics, err = initMetrics(provider.Meter("parent-publication-test"), "test-datacenter")
	if err != nil {
		t.Fatal(err)
	}
	fixture.phaseResult = func(input PhaseRunInput) PhaseRunResult {
		return dispatchPublicationPhaseResult(input, passed, &dispatchResultPublication{Dispatch: testValidatedDispatch(), Config: *publicationTestConfig()})
	}
	return fixture, reader
}

func dispatchPublicationPhaseResult(input PhaseRunInput, passed bool, publication *dispatchResultPublication) PhaseRunResult {
	result := PhaseRunResult{Results: make(map[string]GroupResults), DispatchPublication: publication}
	for _, group := range input.Groups {
		validation := &ValidatorResult{Result: passed, ResultRecord: publicationTestDocuments().Record}
		groupResult := GroupResults{GroupID: group.ID, ValidatorResult: validation, NodeResults: make(map[string]tracker.NodeResult)}
		for _, node := range group.Nodes {
			nodeResult := tracker.NodeResult{Passed: passed}
			if !passed {
				nodeResult.PermanentFailureReason = dispatchPublicationFailureReason
				nodeResult.Error = dispatchPublicationFailureReason
			}
			groupResult.NodeResults[node] = nodeResult
		}
		if !passed {
			validation.FailureReason = dispatchPublicationFailureReason
			groupResult.Error = dispatchPublicationFailureReason
		}
		result.Results[group.ID] = groupResult
	}
	return result
}

func dispatchPublicationOptions(t *testing.T) ScreenTestOptions {
	t.Helper()
	options := dispatchOrchestrationOptions()
	options.LaunchArgs = map[string]any{sharedresultstore.DispatchContractLaunchArg: testDispatchDocument(t, nil)}
	return options
}

func observeDispatchPublication(fixture *dispatchOrchestrationFixture, cancelWorkflow bool) *dispatchPublicationObservation {
	observation := &dispatchPublicationObservation{}
	fixture.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, values converter.EncodedValues) {
		if info.ActivityType.Name == "screentest/prepare_dispatch_record" {
			var args prepareDispatchRecordArgs
			if err := values.Get(&args); err != nil {
				observation.queryErr = err
				return
			}
			observation.prepareArgs = append(observation.prepareArgs, args)
		}
		if info.ActivityType.Name != "screentest/publish_shared_result_store" || observation.started {
			return
		}
		observation.started = true
		encoded, err := fixture.env.QueryWorkflow("tracker_state")
		if err != nil {
			observation.queryErr = err
		} else if err := encoded.Get(&observation.state); err != nil {
			observation.queryErr = err
		}
		fixture.mu.Lock()
		observation.phaseCheckpoints = append([]checkpointPhaseRunUpdateArgs(nil), fixture.phaseCheckpoints...)
		observation.runCheckpoints = append([]checkpointScreentestRunArgs(nil), fixture.runCheckpoints...)
		fixture.mu.Unlock()
		if cancelWorkflow {
			fixture.env.CancelWorkflow()
		}
	})
	return observation
}

func assertDispatchPublicationStartedAfterCheckpoint(t *testing.T, observation *dispatchPublicationObservation, passed bool) {
	t.Helper()
	if !observation.started || observation.queryErr != nil {
		t.Fatalf("result upload did not expose settled state: started=%t, error=%v", observation.started, observation.queryErr)
	}
	assertDispatchPublicationTrackerState(t, observation.state, passed)
	assertDispatchPublicationPhaseCheckpoint(t, observation.phaseCheckpoints, passed)
	wantFailures := 1
	if passed {
		wantFailures = 0
	}
	for _, checkpoint := range observation.runCheckpoints {
		if checkpoint.Status == nil && checkpoint.PhaseCount != nil && *checkpoint.PhaseCount == 1 && checkpoint.FailedNodeCount != nil && *checkpoint.FailedNodeCount == wantFailures {
			return
		}
	}
	t.Fatalf("result upload started before persisting settled run counts: %+v", observation.runCheckpoints)
}

func assertDispatchPublicationFinished(t *testing.T, fixture *dispatchOrchestrationFixture, reader *sdkmetric.ManualReader, passed, canceled bool) {
	t.Helper()
	err := fixture.env.GetWorkflowError()
	if canceled {
		if !fixture.parentContextCanceled || !temporal.IsCanceledError(err) {
			t.Fatalf("parent cancellation did not cancel the run: context canceled=%t, error=%v", fixture.parentContextCanceled, err)
		}
	} else if err != nil || fixture.parentContextCanceled {
		t.Fatalf("result upload changed run completion: context canceled=%t, error=%v", fixture.parentContextCanceled, err)
	}
	assertDispatchPublicationTrackerState(t, dispatchPublicationTrackerState(t, fixture), passed)
	assertDispatchPublicationPhaseCheckpoint(t, fixture.phaseCheckpoints, passed)
	wantStatus, wantMetricStatus := ScreenTestRunStatusCompleted, metricStatusCompleted
	if canceled {
		wantStatus, wantMetricStatus = ScreenTestRunStatusCanceled, metricStatusCancelled
	}
	wantPassed, wantFailed := 0, 1
	if passed {
		wantPassed, wantFailed = 1, 0
	}
	final := fixture.finalCheckpoint(t)
	if final.Status == nil || *final.Status != wantStatus || final.PassedNodeCount == nil || *final.PassedNodeCount != wantPassed || final.FailedNodeCount == nil || *final.FailedNodeCount != wantFailed {
		t.Fatalf("final checkpoint changed settled verdict: %+v", final)
	}
	wantMetrics := map[string]map[string]uint64{
		MetricScreenTestCount:                {wantMetricStatus: 1},
		MetricScreenTestTotalDurationSeconds: {wantMetricStatus: 1},
		MetricScreenTestPhaseDurationSeconds: {metricStatusCompleted: 1},
	}
	if got := collectDispatchOrchestrationMetricCounts(t, reader); !reflect.DeepEqual(got, wantMetrics) {
		t.Fatalf("metric counts = %v, want %v", got, wantMetrics)
	}
	if !reflect.DeepEqual(fixture.releasedNodes, []string{"node-1"}) {
		t.Fatalf("released nodes = %v, want completed run to release its lock", fixture.releasedNodes)
	}
}

func dispatchPublicationTrackerState(t *testing.T, fixture *dispatchOrchestrationFixture) TrackerStateQuery {
	t.Helper()
	encoded, err := fixture.env.QueryWorkflow("tracker_state")
	if err != nil {
		t.Fatal(err)
	}
	var state TrackerStateQuery
	if err := encoded.Get(&state); err != nil {
		t.Fatal(err)
	}
	return state
}

func assertDispatchPublicationTrackerState(t *testing.T, state TrackerStateQuery, passed bool) {
	t.Helper()
	if len(state.Phases) != 1 || len(state.Phases[0].Groups) != 1 {
		t.Fatalf("tracker phases = %+v, want one settled phase and group", state.Phases)
	}
	assertDispatchPublicationPhase(t, state.Phases[0], passed)
	if timing := state.PhaseTiming["1"]; timing == nil || timing.Status != "completed" {
		t.Fatalf("phase timing = %+v, want completed validation", timing)
	}
	wantCount, wantReason := 1, dispatchPublicationFailureReason
	if passed {
		wantCount, wantReason = 0, ""
	}
	if node := state.NodeResults["node-1"]; node.FailureCount != wantCount || node.PermanentFailureReason != wantReason {
		t.Fatalf("node bookkeeping = %+v, want failure count %d and reason %q", node, wantCount, wantReason)
	}
}

func assertDispatchPublicationPhaseCheckpoint(t *testing.T, checkpoints []checkpointPhaseRunUpdateArgs, passed bool) {
	t.Helper()
	if len(checkpoints) != 1 || checkpoints[0].Status != ScreenTestRunStatusCompleted {
		t.Fatalf("phase checkpoints = %+v, want one completed validation checkpoint", checkpoints)
	}
	var phase tracker.Phase
	if err := json.Unmarshal(checkpoints[0].PhaseState, &phase); err != nil {
		t.Fatal(err)
	}
	assertDispatchPublicationPhase(t, &phase, passed)
}

func assertDispatchPublicationPhase(t *testing.T, phase *tracker.Phase, passed bool) {
	t.Helper()
	if len(phase.Groups) != 1 {
		t.Fatalf("phase groups = %+v, want one settled group", phase.Groups)
	}
	wantStatus, wantError, wantFailures := tracker.GroupStatusFailed, dispatchPublicationFailureReason, 1
	if passed {
		wantStatus, wantError, wantFailures = tracker.GroupStatusPassed, "", 0
	}
	group := phase.Groups[0]
	if group.Status != wantStatus || group.Error != wantError || len(phase.GroupFailures) != wantFailures || phase.GroupFailures[group.ID] != wantError {
		t.Fatalf("phase group verdict changed: group=%+v, failures=%v", group, phase.GroupFailures)
	}
	if node := phase.NodeResults["node-1"]; node.Passed != passed || node.Error != wantError || node.PermanentFailureReason != wantError {
		t.Fatalf("phase node verdict changed: %+v", node)
	}
}
