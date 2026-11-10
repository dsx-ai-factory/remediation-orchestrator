// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"strings"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/sharedresultstore"
)

func TestValidateDispatchSingleGroupOptions(t *testing.T) {
	tests := []struct {
		name    string
		options ScreenTestOptions
		wantErr bool
	}{
		{name: "ordinary validator retains unrestricted grouping"},
		{
			name: "unrelated launch arguments retain unrestricted grouping",
			options: ScreenTestOptions{
				LaunchArgs:        map[string]any{"mode": "custom"},
				FixedPhaseConfigs: []FixedPhaseConfig{{PhaseType: fixedPhaseTypeIndividual}},
				SieveConfig:       &SieveConfig{SieveEnabled: true},
			},
		},
		{name: "one single phase", options: singleGroupDispatchOptions()},
		{
			name: "disabled sieve is allowed",
			options: ScreenTestOptions{
				LaunchArgs:        map[string]any{sharedresultstore.DispatchContractLaunchArg: "contract"},
				FixedPhaseConfigs: []FixedPhaseConfig{{PhaseType: fixedPhaseTypeSingle}},
				SieveConfig:       &SieveConfig{SieveEnabled: false, MinimumGroupSize: 2, MaxNodeAttempts: 3},
			},
		},
		{
			name:    "missing fixed phase",
			options: ScreenTestOptions{LaunchArgs: map[string]any{sharedresultstore.DispatchContractLaunchArg: "contract"}},
			wantErr: true,
		},
		{
			name: "multiple single phases",
			options: ScreenTestOptions{
				LaunchArgs:        map[string]any{sharedresultstore.DispatchContractLaunchArg: "contract"},
				FixedPhaseConfigs: []FixedPhaseConfig{{PhaseType: fixedPhaseTypeSingle}, {PhaseType: fixedPhaseTypeSingle}},
			},
			wantErr: true,
		},
		{
			name: "enabled sieve would reuse the contract across retries",
			options: ScreenTestOptions{
				LaunchArgs:        map[string]any{sharedresultstore.DispatchContractLaunchArg: "contract"},
				FixedPhaseConfigs: []FixedPhaseConfig{{PhaseType: fixedPhaseTypeSingle}},
				SieveConfig:       &SieveConfig{SieveEnabled: true},
			},
			wantErr: true,
		},
		{
			name: "present nil contract still opts in",
			options: ScreenTestOptions{
				LaunchArgs:        map[string]any{sharedresultstore.DispatchContractLaunchArg: nil},
				FixedPhaseConfigs: []FixedPhaseConfig{{PhaseType: fixedPhaseTypeIndividual}},
			},
			wantErr: true,
		},
	}
	for _, phaseType := range []string{fixedPhaseTypeIndividual, fixedPhaseTypeRandom, fixedPhaseTypeSlurmTopology, fixedPhaseTypeRegex} {
		options := singleGroupDispatchOptions()
		options.FixedPhaseConfigs[0].PhaseType = phaseType
		tests = append(tests, struct {
			name    string
			options ScreenTestOptions
			wantErr bool
		}{name: phaseType + " grouping is not supported", options: options, wantErr: true})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDispatchSingleGroupOptions(tt.options)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateDispatchSingleGroupOptions() = %v, want error %t", err, tt.wantErr)
			}
			if err != nil && !strings.Contains(err.Error(), sharedresultstore.DispatchContractLaunchArg) {
				t.Errorf("error = %v, want dispatch contract named", err)
			}
		})
	}
}

func TestDispatchGroupingOrchestrationRefusesBeforeSideEffects(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var activityStarts, childStarts int
	env.SetOnActivityStartedListener(func(*activity.Info, context.Context, converter.EncodedValues) { activityStarts++ })
	env.SetOnChildWorkflowStartedListener(func(*workflow.Info, workflow.Context, converter.EncodedValues) { childStarts++ })
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		options := singleGroupDispatchOptions()
		options.FixedPhaseConfigs[0].PhaseType = fixedPhaseTypeIndividual
		return ScreenTestOrchestrationWorkflow_v3(ctx, nil, options)
	})
	err := env.GetWorkflowError()
	if err == nil || !strings.Contains(err.Error(), sharedresultstore.DispatchContractLaunchArg) {
		t.Fatalf("workflow error = %v, want dispatch grouping refusal", err)
	}
	// A nil module also ensures the refusal precedes all dependency access.
	if activityStarts != 0 || childStarts != 0 {
		t.Errorf("started %d activities and %d children before refusal", activityStarts, childStarts)
	}
}

func singleGroupDispatchOptions() ScreenTestOptions {
	return ScreenTestOptions{
		LaunchArgs:        map[string]any{sharedresultstore.DispatchContractLaunchArg: "contract"},
		FixedPhaseConfigs: []FixedPhaseConfig{{PhaseName: "dispatch", PhaseType: fixedPhaseTypeSingle}},
	}
}
