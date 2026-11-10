// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"slices"
	"strings"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/testresultstore/routes"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
)

func TestPhaseRunnerPublishesOnlySupportedDispatchSchema(t *testing.T) {
	for _, test := range []struct {
		name          string
		schema        any
		payload       string
		validatorFail bool
		publishes     bool
	}{
		{name: "supported schema", schema: "dispatch-contract/3.0.0", publishes: true},
		{name: "padded supported schema", schema: " dispatch-contract/3.0.0 \n", publishes: true},
		{name: "empty schema uses default", schema: "", publishes: true},
		{name: "nil schema uses default", publishes: true},
		{name: "NPI passes without a result record", schema: "npi-contract/0.2"},
		{name: "NPI validator failure is preserved", schema: "npi-contract/0.2", validatorFail: true},
		{name: "another protocol may use JSON", schema: "example-contract/1.0", payload: `{"schema_version":"1.0"}`},
		{name: "unknown schema stays with validator", schema: "unknown-contract/1.0", validatorFail: true},
		{name: "whitespace only stays with validator", schema: " \n", validatorFail: true},
		{name: "non-string schema stays with validator", schema: 97, validatorFail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			env, logs := newPublicationTestEnvironment(t)
			validatorResult := ValidatorResult{Result: !test.validatorFail}
			var wantUploads []string
			if test.publishes {
				validatorResult.ResultRecord = publicationTestDocuments().Record
				wantUploads = []string{routes.DispatchesPath, routes.RecordsPath}
			}
			if test.validatorFail {
				validatorResult.FailedTest = "contract_validation"
				validatorResult.FailureReason = "validator rejected the input"
			}
			m, state := configurePhaseUploadTestModule(t, env, validatorResult)
			poster := &publicationTestPoster{}
			configurePublicationTestModule(t, env, m, poster)
			input := phaseUploadTestInput(t)
			if !test.publishes {
				state.contract = "[invocation]\n"
				if test.payload != "" {
					state.contract = test.payload
				}
				input.Options.LaunchArgs[sharedresultstore.DispatchContractLaunchArg] = state.contract
			}
			input.Options.LaunchArgs["dispatch_schema"] = test.schema
			ops := m.wfOps.(WorkflowOps)
			start := ops.ExecuteChildWorkflowFn
			ops.ExecuteChildWorkflowFn = func(ctx workflow.Context, req core.WorkflowExecutionRequest) (*core.ChildWorkflowResult, error) {
				args, ok := req.Args["launch_args"].(map[string]any)
				if !ok || args[sharedresultstore.DispatchContractLaunchArg] != state.contract || args["dispatch_schema"] != test.schema {
					t.Fatalf("validator did not receive the original arguments: %+v", req.Args)
				}
				return start(ctx, req)
			}
			m.wfOps = ops
			env.ExecuteWorkflow(func(ctx workflow.Context) (PhaseRunResult, error) {
				result, err := PhaseRunnerWorkflow_v1(ctx, m, input)
				if err != nil {
					return result, err
				}
				return result, m.publishPhaseDispatchResults(ctx, result)
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var result PhaseRunResult
			if err := env.GetWorkflowResult(&result); err != nil {
				t.Fatal(err)
			}
			group := result.Results["group-1"]
			if state.childStarts != 1 || group.ValidatorResult == nil || group.ValidatorResult.Result != validatorResult.Result || (group.Error != "") != test.validatorFail {
				t.Fatalf("validator execution or verdict changed: children=%d, group=%+v", state.childStarts, group)
			}
			wantPreflight := 0
			if test.publishes {
				wantPreflight = 1
			}
			if len(state.validation) != wantPreflight || len(state.publication) != wantPreflight || !slices.Equal(poster.calls, wantUploads) || (result.DispatchPublication != nil) != test.publishes {
				t.Fatalf("publication selection changed: validations=%d, publications=%d, requests=%v, metadata=%+v", len(state.validation), len(state.publication), poster.calls, result.DispatchPublication)
			}
			wantEvent := history.EventTypePassed
			if test.validatorFail {
				wantEvent = history.EventTypeFailed
			}
			if len(state.events) == 0 || state.events[len(state.events)-1].EventType != wantEvent {
				t.Fatalf("phase event does not match validator verdict %s: %+v", wantEvent, state.events)
			}
			if strings.Contains(logs.String(), "failed to publish") {
				t.Fatalf("schema selection emitted an upload warning: %s", logs.String())
			}
		})
	}
}
