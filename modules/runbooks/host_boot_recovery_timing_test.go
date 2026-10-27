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
)

func TestHostBootRecoveryArgumentReadTiming(t *testing.T) {
	t.Parallel()
	t.Run("login reads node each probe", func(t *testing.T) {
		t.Parallel()
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		args := &WaitForLoginArgs{nodeID: "first", maxAttempts: 2, pollInterval: time.Second}
		var nodes []string
		m := &Module{command: &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
			nodes = append(nodes, a.NodeID)
			args.nodeID = "second"
			if len(nodes) == 1 {
				return nil, fmt.Errorf("not ready")
			}
			return &command.ExecuteCommandResult{}, nil
		}}}
		env.ExecuteWorkflow(func(ctx workflow.Context) (*WaitForLoginResult, error) { return waitForLoginImpl(ctx, m, args) })
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(nodes, []string{"first", "second"}) {
			t.Errorf("nodes=%v", nodes)
		}
	})
	t.Run("enhanced login after boot timer and uptime after callback", func(t *testing.T) {
		t.Parallel()
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		args := &EnhancedPowerCycleArgs{nodeID: "first", waitForLogin: false}
		timers := map[string]time.Duration{}
		bootTimersFired := 0
		env.SetOnTimerScheduledListener(func(id string, d time.Duration) { timers[id] = d })
		env.SetOnTimerFiredListener(func(id string) {
			if timers[id] == 20*time.Minute {
				bootTimersFired++
				args.nodeID = "login-node"
				args.waitForLogin = true
			}
		})
		var nodes []string
		e := &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
			nodes = append(nodes, a.NodeID)
			return &command.ExecuteCommandResult{Stdout: "0 0"}, nil
		}, waitForResponseFunc: func(_ workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
			nodes = append(nodes, a.NodeID)
			args.nodeID = "uptime-node"
			return &command.WaitForResponseResult{Reachable: true}, nil
		}}
		m := &Module{command: e}
		reads := 0
		m.getPowerStateImpl = func(_ workflow.Context, _ *Module, a *GetPowerStateArgs) (*GetPowerStateResult, error) {
			nodes = append(nodes, string(a.nodeID))
			reads++
			if reads == 1 {
				args.nodeID = "power-node"
				return &GetPowerStateResult{State: "Off"}, nil
			}
			return &GetPowerStateResult{State: "On"}, nil
		}
		m.setPowerStateImpl = func(_ workflow.Context, _ *Module, a *SetPowerStateArgs) (*SetPowerStateResult, error) {
			nodes = append(nodes, string(a.nodeID))
			return &SetPowerStateResult{}, nil
		}
		env.ExecuteWorkflow(func(ctx workflow.Context) (*EnhancedPowerCycleResult, error) {
			return enhancedPowerCycleImpl(ctx, m, args)
		})
		if err := env.GetWorkflowError(); err != nil {
			t.Fatal(err)
		}
		var got EnhancedPowerCycleResult
		if err := env.GetWorkflowResult(&got); err != nil {
			t.Fatal(err)
		}
		want := []string{"first", "power-node", "power-node", "login-node", "uptime-node"}
		if !reflect.DeepEqual(nodes, want) || got.Outcome != OutcomeNodeOnline || bootTimersFired != 1 {
			t.Errorf("nodes=%v want=%v result=%+v", nodes, want, got)
		}
	})
}
