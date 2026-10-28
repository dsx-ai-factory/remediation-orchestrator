// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	v3 "github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/3.0.0"
	"github.com/dsx-ai-factory/remediation-orchestrator/validation/schemas/validator"
)

func validDispatchBuildInput() dispatchBuildInput {
	return dispatchBuildInput{
		RunID:          dispatchTestRunID,
		LaunchSequence: 1,
		SentAt:         time.Date(2026, time.October, 16, 12, 34, 56, 123000000, time.FixedZone("PDT", -7*60*60)),
		SuiteName:      "snst",
		Nodes: []NodeRef{
			{Hostname: "node-b", DatacenterNodeID: "registry-b"},
			{Hostname: "node-a", DatacenterNodeID: "registry-a"},
		},
		Invocations: []specInvocation{
			{TestEntryPoint: v3.TestEntryPoint{Reference: "snst-nvssvt:smoke", TestType: "SNST"}},
			{
				TestEntryPoint: v3.TestEntryPoint{Reference: "fast-nccl:single_node", TestType: "SNST"},
				Criteria: []v3.Criterion{{
					CriterionID: "busbw-floor",
					MetricName:  "busbw",
					Operation:   v3.OperationGE,
					Limit:       600.0,
				}},
			},
		},
	}
}

func dispatchTestModule() *fakeScreentest {
	return &fakeScreentest{declaredLaunchArgs: map[testIdentity][]string{
		{scriptName: "screen.star", workflowName: "screen_contract_dispatch_phase"}: {dispatchContractLaunchArg},
	}}
}

func executeDispatchLaunch(t *testing.T, module *fakeScreentest, input dispatchBuildInput) v3.TestInvocationMessage {
	t.Helper()
	action := newLaunchAction(
		pipeline.PhaseSNST,
		groupingUnitNode,
		input.Nodes,
		"screen.star",
		"screen_contract_dispatch_phase",
		input.SuiteName,
		"rack-a",
		1,
		0,
		nil,
		nil,
		input.Invocations,
	)

	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	testWorkflow := func(ctx workflow.Context) error {
		workflow.GetInfo(ctx).WorkflowExecution.RunID = dispatchTestRunID
		launcher := newScreentestLauncher(module, validBindings())
		if err := launcher.ResolveTests(ctx, action.Phase, []suiteTest{{
			SuiteName: action.SuiteName, ScriptName: action.TestScriptName,
			WorkflowName: action.TestWorkflowName, Invocations: action.Invocations,
		}}); err != nil {
			return err
		}
		deps := newFakeCluster().deps()
		deps.ScreenTest = launcher
		_, err := newExecutor(deps).run(ctx, liveScope(t), 42, []PlannedAction{action}, &launchPacing{})
		return err
	}
	env.RegisterWorkflow(testWorkflow)
	env.ExecuteWorkflow(testWorkflow)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("execute dispatch launch: %v", err)
	}
	if len(module.started) != 1 {
		t.Fatalf("launch argument calls = %d, want 1", len(module.started))
	}
	if module.started[0].PhaseName != input.SuiteName {
		t.Errorf("phase override = %q, want suite %q", module.started[0].PhaseName, input.SuiteName)
	}
	contract, ok := module.started[0].LaunchArgs[dispatchContractLaunchArg].(string)
	if !ok || contract == "" {
		t.Fatalf("launch arguments = %#v, want a string %s", module.started[0].LaunchArgs, dispatchContractLaunchArg)
	}
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(contract), &message); err != nil {
		t.Fatalf("decode relayed dispatch contract: %v", err)
	}
	return message
}

func TestBuildDispatchContractProducesStableMessage(t *testing.T) {
	input := validDispatchBuildInput()
	originalNodes := slices.Clone(input.Nodes)
	got, err := buildDispatchContract(input)
	if err != nil {
		t.Fatalf("buildDispatchContract: %v", err)
	}
	schema := validator.NewValidator(validator.NewEmbeddedDispatchSchemaLoader())
	if schemaErr := schema.Validate([]byte(got), v3.SchemaVersion300); schemaErr != nil {
		t.Fatalf("built contract does not match dispatch schema: %v\ncontract: %s", schemaErr, got)
	}
	if !slices.Equal(input.Nodes, originalNodes) {
		t.Error("building dispatch targets changed the caller's node order")
	}

	// Target order is not contract meaning, so node discovery order must not
	// change the message identity or bytes a replay sends.
	reordered := input
	reordered.Nodes = slices.Clone(input.Nodes)
	slices.Reverse(reordered.Nodes)
	again, err := buildDispatchContract(reordered)
	if err != nil {
		t.Fatalf("buildDispatchContract with reordered nodes: %v", err)
	}
	if got != again {
		t.Errorf("reordered node discovery changed the contract:\nfirst:  %s\nsecond: %s", got, again)
	}

	const want = `{"schema_version":"3.0.0","message_id":"7a15ffdf-3526-5a6f-992a-1f27eccac88e","correlation_id":"13996a73-5e84-5aaf-a0b3-8f71a4f9137f","kind":"TEST_INVOCATION","sender":"maestro/touchless","sent_at":"2026-10-16T19:34:56.123Z","test_invocation":{"invocations":[{"invocation_id":"d902cd8e-9adb-53d0-87f0-15e6229e4380","test_entry_point":{"reference":"snst-nvssvt:smoke","test_type":"SNST"},"targets":[{"target_identifiers":[{"target_id":"node-a","target_id_type":"HOSTNAME"},{"target_id":"registry-a","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"},{"target_identifiers":[{"target_id":"node-b","target_id_type":"HOSTNAME"},{"target_id":"registry-b","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"}]},{"invocation_id":"218da6b5-5da3-5a62-b953-73cbaf30eb2c","test_entry_point":{"reference":"fast-nccl:single_node","test_type":"SNST"},"targets":[{"target_identifiers":[{"target_id":"node-a","target_id_type":"HOSTNAME"},{"target_id":"registry-a","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"},{"target_identifiers":[{"target_id":"node-b","target_id_type":"HOSTNAME"},{"target_id":"registry-b","target_id_type":"REGISTRY_ID"}],"target_type":"NODE"}],"criteria":[{"criterion_id":"busbw-floor","metric_name":"busbw","operation":"GE","limit":600}]}]}}`
	if got != want {
		t.Errorf("contract = %s", got)
	}
}

func TestBuildDispatchContractGivesRepeatedTestsDistinctInvocationIDs(t *testing.T) {
	input := validDispatchBuildInput()
	input.Invocations = []specInvocation{input.Invocations[0], input.Invocations[0]}
	contract, err := buildDispatchContract(input)
	if err != nil {
		t.Fatalf("buildDispatchContract: %v", err)
	}
	var message v3.TestInvocationMessage
	if err := json.Unmarshal([]byte(contract), &message); err != nil {
		t.Fatalf("decode contract: %v", err)
	}
	invocations := message.TestInvocation.Invocations
	if len(invocations) != 2 {
		t.Fatalf("invocations = %d, want 2", len(invocations))
	}
	ids := []string{message.MessageID, message.CorrelationID}
	for _, invocation := range invocations {
		ids = append(ids, invocation.InvocationID)
	}
	seen := make(map[string]bool, len(ids))
	for _, value := range ids {
		id, err := uuid.Parse(value)
		if err != nil || id.Version() != 5 {
			t.Errorf("id %q is not UUIDv5: %v", value, err)
		}
		if seen[value] {
			t.Errorf("dispatch reuses id %q across purposes or repeated tests", value)
		}
		seen[value] = true
	}
}

func TestBuildDispatchContractRefusesIncompleteInputs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*dispatchBuildInput)
		want   string
	}{
		{"run identity", func(in *dispatchBuildInput) { in.RunID = "" }, "build dispatch ids"},
		{"send time", func(in *dispatchBuildInput) { in.SentAt = time.Time{} }, "send time"},
		{"invocations", func(in *dispatchBuildInput) { in.Invocations = nil }, "invocations"},
		{"targets", func(in *dispatchBuildInput) { in.Nodes = nil }, "target nodes"},
		{"hostname", func(in *dispatchBuildInput) { in.Nodes[0].Hostname = "" }, "hostname"},
		{"blank hostname", func(in *dispatchBuildInput) { in.Nodes[0].Hostname = " \t" }, "hostname"},
		{"node id", func(in *dispatchBuildInput) { in.Nodes[0].DatacenterNodeID = "" }, "durable node id"},
		{"blank node id", func(in *dispatchBuildInput) { in.Nodes[0].DatacenterNodeID = " \t" }, "durable node id"},
		{"duplicate target", func(in *dispatchBuildInput) { in.Nodes = append(in.Nodes, in.Nodes[0]) }, "appears twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := validDispatchBuildInput()
			tt.mutate(&input)
			_, err := buildDispatchContract(input)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestDispatchLaunchArgsLeavesLegacyLaunchUnchanged(t *testing.T) {
	args, err := dispatchLaunchArgs(nil, LaunchRequest{SuiteName: "legacy"}, nil, 0)
	if err != nil || args != nil {
		t.Errorf("dispatchLaunchArgs legacy = %v, %v; want nil, nil", args, err)
	}
}

func TestDispatchLaunchableNodesRefusesInvalidGateResults(t *testing.T) {
	planned := []NodeRef{
		{Hostname: "node-a", DatacenterNodeID: "registry-a"},
		{Hostname: "node-b", DatacenterNodeID: "registry-b"},
	}
	tests := []struct {
		name       string
		planned    []NodeRef
		launchable []string
		want       string
	}{
		{"empty", planned, nil, "no target nodes"},
		{"unknown", planned, []string{"node-c"}, "unplanned hostname"},
		{"duplicate gate hostname", planned, []string{"node-a", "node-a"}, "returned hostname"},
		{"duplicate planned hostname", append(planned, planned[0]), []string{"node-a"}, "planned target"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := dispatchLaunchableNodes(tt.planned, tt.launchable)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("dispatchLaunchableNodes error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestExecutorBuildsDispatchContractLaunchArgument(t *testing.T) {
	module := dispatchTestModule()
	input := validDispatchBuildInput()
	message := executeDispatchLaunch(t, module, input)
	if message.Kind != v3.DispatchKindTestInvocation || message.Sender != dispatchSenderTouchless {
		t.Errorf("relayed envelope = kind %q sender %q", message.Kind, message.Sender)
	}
	if len(message.TestInvocation.Invocations) != len(input.Invocations) {
		t.Errorf("relayed invocations = %d, want %d", len(message.TestInvocation.Invocations), len(input.Invocations))
	}
}

func TestExecutorBuildsDispatchTargetsFromGateSubset(t *testing.T) {
	module := dispatchTestModule()
	module.launchable = []string{"node-a"}
	message := executeDispatchLaunch(t, module, validDispatchBuildInput())

	for i, invocation := range message.TestInvocation.Invocations {
		if len(invocation.Targets) != 1 {
			t.Fatalf("invocation %d targets = %+v, want the one accepted node", i, invocation.Targets)
		}
		identifiers := invocation.Targets[0].TargetIdentifiers
		if len(identifiers) != 2 || identifiers[0].TargetID != "node-a" || identifiers[1].TargetID != "registry-a" {
			t.Errorf("invocation %d target identifiers = %+v, want node-a and registry-a", i, identifiers)
		}
	}
}

func TestLauncherDispatchSequenceCountsAttemptsButNotLegacyLaunches(t *testing.T) {
	for _, firstAttempt := range []string{"accepted", "refused", "failed"} {
		t.Run(firstAttempt, func(t *testing.T) {
			module := dispatchTestModule()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				workflow.GetInfo(ctx).WorkflowExecution.RunID = dispatchTestRunID
				launcher := newScreentestLauncher(module, validBindings())
				req := launchRequest()
				req.TestScriptName = "screen.star"
				req.TestWorkflowName = "screen_contract_dispatch_phase"
				req.SuiteName = "suite-a"
				req.Invocations = validDispatchBuildInput().Invocations
				if err := launcher.ResolveTests(ctx, req.Phase, []suiteTest{{
					SuiteName: req.SuiteName, ScriptName: req.TestScriptName,
					WorkflowName: req.TestWorkflowName, Invocations: req.Invocations,
				}}); err != nil {
					return err
				}
				switch firstAttempt {
				case "refused":
					module.launchable = []string{"n1"}
				case "failed":
					module.launchErr = errBoom
				}
				outcome, err := launcher.Launch(ctx, liveScope(t), req)
				if firstAttempt == "failed" {
					if err == nil {
						t.Fatal("first launch should fail")
					}
				} else {
					if err != nil {
						return err
					}
					if outcome.IsRefused != (firstAttempt == "refused") {
						t.Fatalf("first launch refused = %t, attempt = %s", outcome.IsRefused, firstAttempt)
					}
				}
				module.launchable, module.launchErr = nil, nil
				legacy := launchRequest()
				if err := launcher.ResolveTests(ctx, legacy.Phase, []suiteTest{{
					ScriptName: legacy.TestScriptName, WorkflowName: legacy.TestWorkflowName,
				}}); err != nil {
					return err
				}
				if _, err := launcher.Launch(ctx, liveScope(t), legacy); err != nil {
					return err
				}
				if _, err := launcher.Launch(ctx, liveScope(t), req); err != nil {
					return err
				}
				var message v3.TestInvocationMessage
				args := module.started[len(module.started)-1].LaunchArgs
				if err := json.Unmarshal([]byte(args[dispatchContractLaunchArg].(string)), &message); err != nil {
					return err
				}
				const wantSecondMessageID = "5ea59b10-72f0-5b56-b241-926737b55a6f"
				if message.MessageID != wantSecondMessageID {
					t.Errorf("second dispatch message ID = %s, want %s", message.MessageID, wantSecondMessageID)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("launch workflow: %v", err)
			}
		})
	}
}
