// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
)

// These calls cross the real command module, including its configuration
// side effects and timeout injection, before reaching a deterministic backend.
func TestHostBootRecoveryCommandBoundary(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"login", "shutdown", "enhanced-v1", "enhanced-v2"} {
		route := route
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			version := workflow.Version(1)
			if route == "enhanced-v2" {
				version = 2
			}
			env.OnGetVersion("enhanced_power_cycle_wait_for_response", workflow.DefaultVersion, workflow.Version(2)).Return(version)
			var commands []command.ExecuteCommandArgs
			var waits []command.WaitForResponseArgs
			backend := &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				commands = append(commands, a)
				return &command.ExecuteCommandResult{Stdout: "0 0"}, nil
			}, waitForResponseFunc: func(_ workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
				waits = append(waits, a)
				return &command.WaitForResponseResult{Reachable: true, Attempts: 2}, nil
			}}
			executor, err := command.NewModule(&command.ModuleConfig{ExecutionMethod: "ssh", DefaultTimeout: "2m"}, map[string]command.CommandExecutor{"ssh": backend}, featureflags.NewMockFeatureFlags(map[string]bool{}))
			if err != nil {
				t.Fatal(err)
			}
			m := &Module{command: executor}
			reads := 0
			m.getPowerStateImpl = func(workflow.Context, *Module, *GetPowerStateArgs) (*GetPowerStateResult, error) {
				reads++
				state := "Off"
				if reads == 2 {
					state = "On"
				}
				return &GetPowerStateResult{State: state}, nil
			}
			m.setPowerStateImpl = func(_ workflow.Context, _ *Module, a *SetPowerStateArgs) (*SetPowerStateResult, error) {
				if a.State != "On" || a.nodeID != "node-1" {
					t.Errorf("set=%+v", a)
				}
				return &SetPowerStateResult{}, nil
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				switch route {
				case "login":
					r, e := waitForLoginImpl(ctx, m, &WaitForLoginArgs{nodeID: "node-1"})
					if e != nil || r == nil || !r.LoginAvailable || r.Attempts != 1 {
						return fmt.Errorf("login=%+v %v", r, e)
					}
				case "shutdown":
					r, e := gracefulShutdownImpl(ctx, m, &GracefulShutdownArgs{nodeID: "node-1"})
					if e != nil || r == nil || !r.Initiated {
						return fmt.Errorf("shutdown=%+v %v", r, e)
					}
				default:
					r, e := enhancedPowerCycleImpl(ctx, m, &EnhancedPowerCycleArgs{nodeID: "node-1", waitForLogin: true})
					if e != nil || r == nil || r.Outcome != OutcomeNodeOnline {
						return fmt.Errorf("enhanced=%+v %v", r, e)
					}
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var want []command.ExecuteCommandArgs
			switch route {
			case "login":
				want = []command.ExecuteCommandArgs{{NodeID: "node-1", Command: "id", Timeout: 2 * time.Minute}}
			case "shutdown":
				want = []command.ExecuteCommandArgs{{NodeID: "node-1", Command: "sudo", Args: []string{"shutdown", "-h", "now"}, Timeout: 2 * time.Minute}}
			case "enhanced-v2":
				want = []command.ExecuteCommandArgs{{NodeID: "node-1", Command: "cat", Args: []string{"/proc/uptime"}, Timeout: 2 * time.Minute}}
			}
			if !reflect.DeepEqual(commands, want) {
				t.Errorf("commands=%+v want=%+v", commands, want)
			}
			var wantWait []command.WaitForResponseArgs
			if route == "enhanced-v1" || route == "enhanced-v2" {
				wantWait = []command.WaitForResponseArgs{{NodeID: "node-1", PollInterval: time.Minute, MaxDuration: 20 * time.Minute}}
			}
			if !reflect.DeepEqual(waits, wantWait) {
				t.Errorf("waits=%+v want=%+v", waits, wantWait)
			}
		})
	}
}
