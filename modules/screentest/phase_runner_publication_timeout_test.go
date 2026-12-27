// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"strings"
	"testing"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
)

func TestPhaseRunnerPublicationFailureKeepsValidatedTestRunnable(t *testing.T) {
	for _, test := range []struct {
		name    string
		failure error
		passed  bool
	}{
		{name: "token attempt timeout before a passing validator", failure: temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, nil), passed: true},
		{name: "publication budget exhausted before a failing validator", failure: temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_SCHEDULE_TO_CLOSE, nil)},
		{name: "timeout retaining an earlier cancellation", failure: temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, temporal.NewCanceledError("earlier attempt")), passed: true},
		{name: "upload-only cancellation before a passing validator", failure: temporal.NewCanceledError("dispatch upload canceled"), passed: true},
		{name: "cancellation retaining an earlier timeout", failure: temporal.NewCanceledErrorWithOptions(temporal.CanceledErrorOptions{Cause: temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, nil)})},
	} {
		t.Run(test.name, func(t *testing.T) {
			env, logs := newPublicationTestEnvironment(t)
			m, state := configurePhaseUploadTestModule(t, env, ValidatorResult{Result: test.passed, ResultRecord: publicationTestDocuments().Record})
			state.publicationError = test.failure
			poster := &publicationTestPoster{}
			configurePublicationTestModule(t, env, m, poster)
			env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
				return PhaseRunnerWorkflow_v1(ctx, m, phaseUploadTestInput(t))
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("upload failure prevented test execution: %v", err)
			}
			var result PhaseRunResult
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatal(err)
			}
			if len(state.validation) != 1 || state.childStarts != 1 || len(state.publication) == 0 || len(state.publication) > 3 {
				t.Fatalf("validation=%d, test starts=%d, upload attempts=%d", len(state.validation), state.childStarts, len(state.publication))
			}
			for _, args := range state.publication {
				if args.RunID != "dispatch-run" || args.Publication != publicationTestDestination(t) {
					t.Fatalf("upload retry changed its run or destination: %+v", args)
				}
			}
			group := result.Results["group-1"]
			if group.ValidatorResult == nil || group.ValidatorResult.Result != test.passed || (group.Error == "") != test.passed || len(group.NodeResults) != 0 {
				t.Fatalf("upload failure changed the validator result: %+v", group)
			}
			if !strings.Contains(logs.String(), `level=WARN msg="failed to publish validated dispatch"`) {
				t.Fatalf("upload failure did not produce a local warning: %s", logs.String())
			}
			if result.DispatchPublication == nil || result.DispatchPublication.Dispatch != testValidatedDispatch() || result.DispatchPublication.Config != publicationTestDestination(t) {
				t.Fatalf("upload failure lost publication handoff: %+v", result.DispatchPublication)
			}
			wantStatus, wantEvent := HostStatusFailed, history.EventTypeFailed
			if test.passed {
				wantStatus, wantEvent = HostStatusPassed, history.EventTypePassed
			}
			checkpoint := state.checkpoints[len(state.checkpoints)-1]
			if checkpoint.Status != ScreenTestRunStatusCompleted || checkpoint.TestStatus != wantStatus || (test.passed && checkpoint.Error != nil) {
				t.Fatalf("upload failure changed the test checkpoint: %+v", checkpoint)
			}
			if state.events[len(state.events)-1].EventType != wantEvent || len(poster.calls) != 0 {
				t.Fatalf("test completion changed after upload failure: events=%+v, requests=%v", state.events, poster.calls)
			}
		})
	}
}
