// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

func TestHostBMCPowerLegacyPollCount(t *testing.T) {
	t.Parallel()
	for _, countVersion := range []workflow.Version{workflow.DefaultVersion, 1} {
		t.Run(fmt.Sprintf("legacy poll count=%d", countVersion), func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion("poll_reboot_wait_for_response", workflow.DefaultVersion, workflow.Version(2)).Return(workflow.DefaultVersion)
			env.OnGetVersion("shorten_reboot_poll_count", workflow.DefaultVersion, workflow.Version(1)).Return(countVersion)
			var trace []string
			env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { trace = append(trace, "sleep "+d.String()) })
			m := &Module{command: &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				if a.NodeID != "node-1" || a.Command != "echo" || !reflect.DeepEqual(a.Args, []string{"test"}) {
					t.Errorf("args=%+v", a)
				}
				trace = append(trace, "probe")
				return &command.ExecuteCommandResult{ExitCode: 1}, nil
			}}}
			env.ExecuteWorkflow(func(ctx workflow.Context) (*PollRebootResult, error) {
				return pollReboot(ctx, m, &PollRebootArgs{config: &ClusterConfig{RebootPollInterval: "2s"}, NodeID: "node-1"})
			})
			if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
				t.Fatalf("error=%v", env.GetWorkflowError())
			}
			var got PollRebootResult
			if err := env.GetWorkflowResult(&got); err != nil || got != (PollRebootResult{}) {
				t.Fatalf("got=%+v err=%v", got, err)
			}
			count := 15
			if countVersion == workflow.DefaultVersion {
				count = 60
			}
			var want []string
			for range count {
				want = append(want, "probe", "sleep 2s")
			}
			if !reflect.DeepEqual(trace, want) {
				t.Fatalf("trace=%v want=%v", trace, want)
			}
		})
	}
}

func TestHostBMCPowerMutableStates(t *testing.T) {
	// Do not run in parallel: this exported policy is process-wide.
	old := ValidPowerStates
	t.Cleanup(func() { ValidPowerStates = old })
	ValidPowerStates = []string{"Custom"}
	if !isValidPowerState("custom") || isValidPowerState("On") {
		t.Fatal("updated power states ignored")
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := setPowerStateImpl(ctx, &Module{}, &SetPowerStateArgs{State: "Custom"})
		if err == nil || err.Error() != "node registry is not set" {
			t.Fatalf("validation order: %v", err)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}

func bmcPowerModule(e command.CommandExecutor) *Module {
	m := &Module{command: e, nodeRegistry: &mockRegistry{node: &noderegistry.DatacenterNode{Hostname: "node.example.test", DatacenterNodeID: "node-1"}}, featureFlags: featureflags.NewMockFeatureFlags(nil)}
	m.getControlHostImpl = func(workflow.Context, *Module, *getControlHostArgs) (*getControlHostResult, error) {
		return &getControlHostResult{node: &noderegistry.DatacenterNode{DatacenterNodeID: "control-1"}}, nil
	}
	m.bmcPasswordResetImpl = func(workflow.Context, *Module, *bmcPasswordResetArgs) (*bmcPasswordResetResult, error) {
		return &bmcPasswordResetResult{}, nil
	}
	return m
}

func bmcPowerConfig() *ClusterConfig {
	return &ClusterConfig{BmcNetwork: "example.test", BmcRedfishUser: "operator", BmcOperationWait: "2s", BmcRecoveryWait: "1ms", RebootPollInterval: "1s"}
}

func TestHostBMCPowerConfigurationTiming(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"cycle", "reset", "bmc"} {
		t.Run(op, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			c := bmcPowerConfig()
			var timers []time.Duration
			env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { timers = append(timers, d) })
			e := &mockCommandModule{executeCommandFunc: unexpectedCommand, waitForResponseFunc: unexpectedWaitForResponse}
			e.executeCommandFunc = func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				if len(a.Args) > 0 && a.Args[len(a.Args)-1] == "off" {
					c.BmcOperationWait = "3s"
				}
				if len(a.Args) > 0 && a.Args[len(a.Args)-1] == "reset" {
					c.BmcOperationWait = "4s"
				}
				if len(a.Args) > 0 && a.Args[len(a.Args)-1] == "cold" {
					c.BmcRecoveryWait = "5ms"
				}
				return &command.ExecuteCommandResult{Stdout: "0 0"}, nil
			}
			e.waitForResponseFunc = func(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
				return &command.WaitForResponseResult{Reachable: true}, nil
			}
			m := bmcPowerModule(e)
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				switch op {
				case "cycle":
					_, err := powerCycleNodeImpl(ctx, m, &PowerCycleNodeArgs{config: c, nodeID: "node-1"})
					return err
				case "reset":
					_, err := powerResetNode(ctx, m, &PowerResetNodeArgs{config: c, nodeID: "node-1"})
					return err
				default:
					_, err := bmcResetImpl(ctx, m, &BmcResetArgs{config: c, nodeID: "node-1"})
					return err
				}
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			want := map[string][]time.Duration{"cycle": {5 * time.Millisecond, 2 * time.Second, 3 * time.Second}, "reset": {4 * time.Second}, "bmc": {5 * time.Millisecond}}[op]
			if !reflect.DeepEqual(timers, want) {
				t.Fatalf("timer read timing: got %v want %v", timers, want)
			}
		})
	}
	t.Run("uptime arguments after wait", func(t *testing.T) {
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		a := &PollRebootArgs{config: bmcPowerConfig(), NodeID: "node-1"}
		e := &mockCommandModule{executeCommandFunc: unexpectedCommand, waitForResponseFunc: unexpectedWaitForResponse}
		e.waitForResponseFunc = func(ctx workflow.Context, w command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
			if w.NodeID != "node-1" {
				t.Error(w)
			}
			a.NodeID = "node-2"
			a.rebootIssuedAt = workflow.Now(ctx).Add(-time.Minute)
			return &command.WaitForResponseResult{Reachable: true}, nil
		}
		e.executeCommandFunc = func(_ workflow.Context, c command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
			if c.NodeID != "node-2" {
				t.Errorf("uptime used stale node %q", c.NodeID)
			}
			return &command.ExecuteCommandResult{Stdout: "30 0"}, nil
		}
		env.ExecuteWorkflow(func(ctx workflow.Context) (*PollRebootResult, error) {
			a.rebootIssuedAt = workflow.Now(ctx)
			return pollReboot(ctx, &Module{command: e}, a)
		})
		var got PollRebootResult
		if err := env.GetWorkflowResult(&got); err != nil || !got.RebootConfirmed {
			t.Fatalf("result=%v error=%v", got, err)
		}
	})
}
