// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

func TestHostGPUResetLegacyFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, failAt, stdout, want           string
		wantCommands, wantLocks, wantUnlocks int
	}{
		{"count transport", "count", "", "failed to get GPU count on node node-1: sentinel", 1, 0, 0},
		{"count parse", "", "bad", "failed to parse GPU count", 1, 0, 0},
		{"count mismatch", "", "2", "GPU count mismatch: expected 1 GPUs but found 2 GPUs on node node-1", 1, 0, 0},
		{"process check", "check", "1", "failed to check GPU processes on node node-1: sentinel", 2, 0, 0},
		{"lock", "lock", "1", "failed to lock GPU services on node node-1: sentinel", 2, 1, 0},
		{"reset transport", "reset", "1", "failed to reset GPUs after retries: sentinel", 3, 1, 0},
		{"driver missing", "driver", "1", "GPU driver not loaded: 1 out of 1 GPUs have no driver on node node-1", 3, 1, 0},
		{"exhausted retries", "partial", "1", "GPU reset failed after 4 attempts: 1 out of 1 GPUs failed to reset on node node-1", 6, 1, 0},
		{"verify transport", "verify", "1", "driver not loaded after reset: sentinel", 4, 1, 0},
		{"verify exit", "verify-exit", "1", "driver not loaded after reset: %!w(<nil>)", 4, 1, 0},
		{"unlock", "unlock", "1", "failed to unlock GPU services on node node-1: sentinel", 4, 1, 1},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sentinel := errors.New("sentinel")
			commands, locks, unlocks := 0, 0, 0
			executor := &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				commands++
				stage := "verify"
				result := &command.ExecuteCommandResult{}
				switch {
				case commands == 1:
					stage = "count"
					result.Stdout = tc.stdout
				case commands == 2:
					stage = "check"
				case slices.Contains(a.Args, "--gpu-reset"):
					stage = "reset"
					result.Stdout = "GPU0 was successfully reset."
					if tc.failAt == "partial" {
						result.Stdout = "failed"
					}
					if tc.failAt == "driver" {
						result.Stdout = "Driver Not Loaded"
					}
				}
				if stage == tc.failAt {
					return nil, sentinel
				}
				if stage == "verify" && tc.failAt == "verify-exit" {
					result.ExitCode = 1
				}
				return result, nil
			}}
			lock := func(workflow.Context, *Module, *lockGPUServicesArgs) (*lockGPUServicesResult, error) {
				locks++
				if tc.failAt == "lock" {
					return nil, sentinel
				}
				return &lockGPUServicesResult{lockedServices: []string{"operator-service"}}, nil
			}
			unlock := func(workflow.Context, *Module, *unlockGPUServicesArgs) (*unlockGPUServicesResult, error) {
				unlocks++
				if tc.failAt == "unlock" {
					return nil, sentinel
				}
				return &unlockGPUServicesResult{}, nil
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var got error
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				_, got = gpuResetLegacyImpl(ctx, &Module{command: executor, lockGPUServicesImpl: lock, unlockGPUServicesImpl: unlock}, &GPUResetArgs{config: &ClusterConfig{GPUsPerNode: "1"}, nodeID: "node-1"})
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if got == nil || !strings.Contains(got.Error(), tc.want) || commands != tc.wantCommands || locks != tc.wantLocks || unlocks != tc.wantUnlocks {
				t.Fatalf("error=%v commands=%d lock=%d unlock=%d; want=%+v", got, commands, locks, unlocks, tc)
			}
			if slices.Contains([]string{"count", "check", "lock", "reset", "verify", "unlock"}, tc.failAt) && !errors.Is(got, sentinel) {
				t.Fatal("lost wrapped cause")
			}
		})
	}
}
