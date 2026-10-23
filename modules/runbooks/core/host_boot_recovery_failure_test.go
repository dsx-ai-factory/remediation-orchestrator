// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

func TestHostBootRecoveryEnhancedFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, initial, fail, readState, outcome, reason, message string
		reads, sets                                              int
	}{
		{"read initial", "On", "read1", "", OutcomeFailed, FailureReasonBmcUnreachable, "Failed to query initial power state: failure", 1, 0},
		{"unknown initial", "Standby", "", "", OutcomeFailed, FailureReasonUnknownInitialState, "Unexpected initial power state: Standby", 1, 0},
		{"off command", "On", "set1", "", OutcomeFailed, FailureReasonPowerOffFailed, "Failed to force power off: failure", 1, 1},
		{"off read", "On", "read2", "", OutcomeFailed, FailureReasonPowerOffFailed, "Failed to verify power off: failure", 2, 1},
		{"off mismatch", "On", "", "On", OutcomeFailed, FailureReasonPowerOffFailed, "Expected Off, got On", 2, 1},
		{"on command", "Off", "set1", "", OutcomePoweredOff, FailureReasonPowerOnFailed, "Failed to power on: failure", 1, 1},
		{"on read", "Off", "read2", "", OutcomePoweredOff, FailureReasonPowerOnFailed, "Failed to verify power on: failure", 2, 1},
		{"on mismatch", "Off", "", "Off", OutcomePoweredOff, FailureReasonPowerOnFailed, "Expected On, got Off", 2, 1},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			reads, sets := 0, 0
			operations := PowerCycleOperations{}
			operations.Read = func(workflow.Context) (*GetPowerStateResult, error) {
				reads++
				if tc.fail == fmt.Sprintf("read%d", reads) {
					return nil, errors.New("failure")
				}
				state := tc.initial
				if reads > 1 {
					state = tc.readState
				}
				return &GetPowerStateResult{State: state}, nil
			}
			operations.Set = func(_ workflow.Context, state string) error {
				sets++
				want := "On"
				if tc.initial == "On" {
					want = "ForceOff"
				}
				if state != want {
					t.Errorf("state=%s want=%s", state, want)
				}
				if tc.fail == fmt.Sprintf("set%d", sets) {
					return errors.New("failure")
				}
				return nil
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (*EnhancedPowerCycleResult, error) {
				return EnhancedPowerCycle(ctx, nil, func() string { return "" }, func() bool { return false }, operations)
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var got EnhancedPowerCycleResult
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatal(err)
			}
			initial := tc.initial
			if tc.fail == "read1" {
				initial = "Unknown"
			}
			want := EnhancedPowerCycleResult{Outcome: tc.outcome, FailureReason: tc.reason, InitialPowerState: initial, FinalPowerState: "Unknown", Message: tc.message}
			if got != want || reads != tc.reads || sets != tc.sets {
				t.Errorf("result=%+v want=%+v reads/sets=%d/%d", got, want, reads, sets)
			}
		})
	}
}

func TestHostBootRecoveryLoginFailures(t *testing.T) {
	t.Parallel()
	for _, version := range []workflow.Version{workflow.DefaultVersion, 1, 2} {
		for _, failure := range []string{"error", "unreachable", "uptime-error", "uptime-stale"} {
			if version != 2 && (failure == "uptime-error" || failure == "uptime-stale") {
				continue
			}
			version, failure := version, failure
			t.Run(fmt.Sprintf("%d/%s", version, failure), func(t *testing.T) {
				t.Parallel()
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				env.OnGetVersion("enhanced_power_cycle_wait_for_response", workflow.DefaultVersion, workflow.Version(2)).Return(version)
				reads, legacy, wait, uptime := 0, 0, 0, 0
				e := &hostWaitExecutor{hostPreparationExecutor: &hostPreparationExecutor{execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					uptime++
					if !reflect.DeepEqual(a, command.ExecuteCommandArgs{NodeID: "node-1", Command: "cat", Args: []string{"/proc/uptime"}}) {
						t.Errorf("uptime args=%+v", a)
					}
					if failure == "uptime-error" {
						return nil, errors.New("failure")
					}
					return &command.ExecuteCommandResult{Stdout: "999999 0"}, nil
				}}, wait: func(_ workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
					wait++
					if a != (command.WaitForResponseArgs{NodeID: "node-1", PollInterval: time.Minute, MaxDuration: 20 * time.Minute}) {
						t.Errorf("wait=%+v", a)
					}
					if failure == "error" {
						return nil, errors.New("failure")
					}
					return &command.WaitForResponseResult{Reachable: failure != "unreachable", Attempts: 4}, nil
				}}
				operations := PowerCycleOperations{}
				operations.Read = func(workflow.Context) (*GetPowerStateResult, error) {
					reads++
					state := "Off"
					if reads == 2 {
						state = "On"
					}
					return &GetPowerStateResult{State: state}, nil
				}
				operations.Set = func(_ workflow.Context, state string) error {
					if state != "On" {
						t.Errorf("state=%s", state)
					}
					return nil
				}
				operations.LegacyLogin = func(workflow.Context) (*WaitForLoginResult, error) {
					legacy++
					if failure == "error" {
						return nil, errors.New("failure")
					}
					return &WaitForLoginResult{Attempts: 4}, nil
				}
				env.ExecuteWorkflow(func(ctx workflow.Context) (*EnhancedPowerCycleResult, error) {
					return EnhancedPowerCycle(ctx, e, func() string { return "node-1" }, func() bool { return true }, operations)
				})
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				var got EnhancedPowerCycleResult
				if err := env.GetWorkflowResult(&got); err != nil {
					t.Fatal(err)
				}
				message := "SSH not available after 4 attempts"
				if failure == "error" {
					message = "Login wait error: failure"
				}
				if failure == "uptime-error" {
					message = "failed to read /proc/uptime: failure"
				}
				if failure == "uptime-stale" {
					message = "uptime 277h46m39s is not less than time since reboot was issued (25m0s): reboot may not have occurred"
				}
				want := EnhancedPowerCycleResult{Outcome: OutcomePoweredOn, FailureReason: FailureReasonLoginTimeout, InitialPowerState: "Off", FinalPowerState: "On", BootAttempts: 1, Message: message}
				if got != want {
					t.Errorf("got=%+v want=%+v", got, want)
				}
				if version == workflow.DefaultVersion {
					if legacy != 1 || wait != 0 || uptime != 0 {
						t.Errorf("calls=%d/%d/%d", legacy, wait, uptime)
					}
				} else if wait != 1 || legacy != 0 || (uptime == 1) != (failure == "uptime-error" || failure == "uptime-stale") {
					t.Errorf("calls=%d/%d/%d", legacy, wait, uptime)
				}
			})
		}
	}
}

func TestHostBootRecoveryCancellation(t *testing.T) {
	t.Parallel()
	for _, route := range []string{"wait", "login", "ensure-wait", "ensure-settle", "enhanced-off", "enhanced-on", "enhanced-boot"} {
		route := route
		t.Run(route, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			calls := 0
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				child, cancel := workflow.WithCancel(ctx)
				defer cancel()
				operations := PowerCycleOperations{}
				switch route {
				case "wait":
					cancel()
					r, e := WaitBoot(child, BootOptions{TargetPost: "ready"}, nil)
					if r != nil || !temporal.IsCanceledError(e) || e.Error() != "failed to sleep during boot poll: canceled" {
						return fmt.Errorf("wait=%+v %v", r, e)
					}
				case "login":
					executor := hostPreparationCommandExecutor(func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
						calls++
						cancel()
						return nil, errors.New("unavailable")
					})
					r, e := WaitForLogin(child, executor, func() string { return "" }, LoginOptions{})
					if r != nil || !temporal.IsCanceledError(e) || e.Error() != "failed to sleep during login poll: canceled" || calls != 1 {
						return fmt.Errorf("login=%+v %v calls=%d", r, e, calls)
					}
				case "ensure-wait":
					wait := func(workflow.Context, BootOptions) (*WaitBootResult, error) {
						calls++
						return nil, temporal.NewCanceledError()
					}
					r, e := EnsureBoot(child, EnsureBootOptions{BootOptions: BootOptions{TargetPost: "ready"}}, wait, nil)
					if e != nil || r == nil || *r != (EnsureBootResult{Attempts: 3}) || calls != 3 {
						return fmt.Errorf("ensure=%+v %v calls=%d", r, e, calls)
					}
				case "ensure-settle":
					wait := func(workflow.Context, BootOptions) (*WaitBootResult, error) {
						calls++
						return &WaitBootResult{}, nil
					}
					restart := func(workflow.Context) error {
						cancel()
						return nil
					}
					r, e := EnsureBoot(child, EnsureBootOptions{BootOptions: BootOptions{TargetPost: "ready"}}, wait, restart)
					if r != nil || !temporal.IsCanceledError(e) || e.Error() != "failed to sleep after force restart: canceled" || calls != 1 {
						return fmt.Errorf("ensure=%+v %v", r, e)
					}
				default:
					initial := "Off"
					stage := "after power on"
					outcome := OutcomePoweredOff
					final := "Unknown"
					attempts := 0
					if route == "enhanced-off" {
						initial = "On"
						stage = "after power off"
						outcome = OutcomeFailed
					}
					if route == "enhanced-boot" {
						stage = "during boot wait"
						outcome = OutcomePoweredOn
						final = "On"
						attempts = 1
					}
					operations.Read = func(workflow.Context) (*GetPowerStateResult, error) {
						calls++
						if calls == 1 {
							return &GetPowerStateResult{State: initial}, nil
						}
						cancel()
						return &GetPowerStateResult{State: "On"}, nil
					}
					operations.Set = func(_ workflow.Context, state string) error {
						want := "On"
						if route == "enhanced-off" {
							want = "ForceOff"
						}
						if state != want {
							t.Errorf("state=%s", state)
						}
						if route != "enhanced-boot" {
							cancel()
						}
						return nil
					}
					r, e := EnhancedPowerCycle(child, nil, func() string { return "" }, func() bool { return false }, operations)
					want := EnhancedPowerCycleResult{Outcome: outcome, InitialPowerState: initial, FinalPowerState: final, BootAttempts: attempts, Message: "Sleep interrupted " + stage + ": canceled"}
					if e != nil || r == nil || *r != want {
						return fmt.Errorf("enhanced=%+v %v want=%+v", r, e, want)
					}
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
