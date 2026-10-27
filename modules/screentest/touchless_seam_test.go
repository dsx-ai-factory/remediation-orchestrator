// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/touchless"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestTouchlessSeamForwardsGateSubsetLaunchArgs(t *testing.T) {
	defaults := map[string]any{
		dispatchContractLaunchArg: "template",
		"dispatch_schema":         "dispatch-contract/3.0.0",
		"results_format":          "maestro3.0,maestro2.0",
	}
	scriptID := uuid.New()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	m := &Module{
		tenantWorkflowExecutor: singleTenantWorkflowExecutor(),
		Worker:                 worker.NewMockWorker(),
		wfOps: WorkflowOps{HasEntrypointFn: func(_ workflow.Context, kind scriptrt.EntrypointType, scriptName, entrypointName string) (bool, error) {
			if kind != ScreenTestEntrypoint || scriptName != "screen.star" || entrypointName != createEntrypointName("contract") {
				t.Errorf("entrypoint lookup = (%q, %q, %q), want the resolved screen test", kind, scriptName, entrypointName)
			}
			return true, nil
		}},
		resolveScreenTestOptionsFn: temporalutil.NewExecuteActivityFunc[resolveScreenTestOptionsArgs, screenTestOptions](
			"screentest", "resolve_screen_test_options", nil, temporalutil.DefaultFastTimeout),
		executeScreenTestCanLaunchFn: temporalutil.NewExecuteActivityFunc[executeScreenTestCanLaunchFnArgs, executeScreenTestCanLaunchFnResult](
			"screentest", "execute_screen_test_can_launch_fn", nil, temporalutil.DefaultFastTimeout),
	}
	var resolveArgs resolveScreenTestOptionsArgs
	env.RegisterActivityWithOptions(
		func(_ context.Context, args resolveScreenTestOptionsArgs) (*screenTestOptions, error) {
			resolveArgs = args
			return &screenTestOptions{
				ScriptID:     scriptID,
				LaunchArgs:   maps.Clone(defaults),
				PhaseConfigs: []*FixedPhaseConfig{{PhaseName: "Contract", PhaseType: fixedPhaseTypeSingle}},
				NodeLockMode: NodeLockBestEffort,
			}, nil
		},
		activity.RegisterOptions{Name: "screentest/resolve_screen_test_options"},
	)
	var gateArgs executeScreenTestCanLaunchFnArgs
	env.RegisterActivityWithOptions(
		func(_ context.Context, args executeScreenTestCanLaunchFnArgs) (*executeScreenTestCanLaunchFnResult, error) {
			gateArgs = args
			return &executeScreenTestCanLaunchFnResult{Hostnames: []string{"node-b"}}, nil
		},
		activity.RegisterOptions{Name: "screentest/execute_screen_test_can_launch_fn"},
	)
	var childOptions []ScreenTestOptions
	env.RegisterWorkflowWithOptions(
		func(_ workflow.Context, options ScreenTestOptions) error {
			childOptions = append(childOptions, options)
			return nil
		},
		workflow.RegisterOptions{Name: ScreenTestOrchestrationWorkflowName},
	)
	var resolved touchless.ResolvedScreenTest
	var launched bool
	var workflowID, contract string
	var accepted, builderHostnames []string
	var builderCalls int
	var launchArgsFor pipeline.LaunchArgsFor = func(hostnames []string) (map[string]any, error) {
		builderCalls++
		builderHostnames = slices.Clone(hostnames)
		// The adapter transports an opaque contract; the dispatch builder owns
		// schema validation, while this payload exposes which nodes it receives.
		encoded, err := json.Marshal(map[string]any{"accepted_hostnames": hostnames})
		if err != nil {
			return nil, err
		}
		contract = string(encoded)
		return map[string]any{dispatchContractLaunchArg: contract}, nil
	}
	seam := TouchlessSeam{Module: m}
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		resolved, err = seam.ResolveScreenTest(ctx, "screen.star", "contract")
		if err != nil {
			return err
		}
		launched, workflowID, accepted, err = seam.LaunchScreenTest(ctx, resolved,
			[]string{"node-a", "node-b"}, []string{"pipeline-test"}, 4, launchArgsFor, 1)
		return err
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("touchless seam launch: %v", err)
	}
	if resolveArgs.ScriptName != "screen.star" || resolveArgs.EntrypointName != createEntrypointName("contract") {
		t.Errorf("resolution args = %+v, want the requested screen test", resolveArgs)
	}
	if !resolved.DeclaresLaunchArg(dispatchContractLaunchArg) || !resolved.DeclaresLaunchArg("results_format") || resolved.DeclaresLaunchArg("undeclared") {
		t.Error("resolved seam metadata does not match the registered launch argument names")
	}
	validator, ok := resolved.Handle().(*Validator)
	if !ok || validator.scriptID != scriptID {
		t.Fatalf("resolved handle = %#v, want the validator with script ID %s", resolved.Handle(), scriptID)
	}
	if gateArgs.ScriptName != "screen.star" || gateArgs.WorkflowName != "contract" || !slices.Equal(gateArgs.Hostnames, []string{"node-a", "node-b"}) {
		t.Errorf("gate args = %+v, want the requested screen test and both nodes", gateArgs)
	}
	if !launched || workflowID == "" || len(childOptions) != 1 {
		t.Fatalf("launch = (%t, %q), child starts = %d; want one started orchestration child", launched, workflowID, len(childOptions))
	}
	wantAccepted := []string{"node-b"}
	if builderCalls != 1 || !slices.Equal(builderHostnames, wantAccepted) || !slices.Equal(accepted, wantAccepted) {
		t.Errorf("builder calls = %d, builder hostnames = %v, accepted = %v; want one call with %v", builderCalls, builderHostnames, accepted, wantAccepted)
	}
	got := childOptions[0]
	if got.NodeSelection == nil || !slices.Equal(got.NodeSelection.ExplicitNodes, wantAccepted) {
		t.Errorf("child node selection = %+v, want the gate's accepted subset", got.NodeSelection)
	}
	wantArgs := maps.Clone(defaults)
	wantArgs[dispatchContractLaunchArg] = contract
	if contract == "" || !reflect.DeepEqual(got.LaunchArgs, wantArgs) {
		t.Errorf("child launch args = %v, want %v", got.LaunchArgs, wantArgs)
	}
	if got.MaxParallelTests != 4 || got.SieveConfig != nil || got.NodeLockMode != NodeLockBestEffort ||
		len(got.FixedPhaseConfigs) != 1 || got.FixedPhaseConfigs[0].PhaseType != fixedPhaseTypeSingle || !slices.Equal(got.Tags, []string{"pipeline-test"}) {
		t.Errorf("child options = %+v, want registered grouping and lock mode, sieve disabled, requested parallelism and tags", got)
	}
	if !reflect.DeepEqual(validator.launchArgs, defaults) {
		t.Errorf("validator defaults = %v, want unchanged %v", validator.launchArgs, defaults)
	}
}
