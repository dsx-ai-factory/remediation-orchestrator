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
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type hostWaitExecutor struct {
	*hostPreparationExecutor
	wait func(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error)
}

func (e *hostWaitExecutor) WaitForResponse(ctx workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return e.wait(ctx, a)
}

func TestHostBootRecoveryBootCharacterization(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name     string
		posts    []string
		failures map[int]bool
		want     WaitBootResult
		calls    int
	}{
		{"target", []string{"aa", "ready"}, nil, WaitBootResult{Booted: true, PostCode: "ready"}, 2},
		{"stuck", []string{"aa", "aa"}, nil, WaitBootResult{PostCode: "aa", StuckDetected: true}, 2},
		{"error retains previous", []string{"aa", "", "aa"}, map[int]bool{1: true}, WaitBootResult{PostCode: "aa", StuckDetected: true}, 3},
		{"empty is not stuck", []string{"", "", "", ""}, nil, WaitBootResult{}, 4},
		{"timeout", []string{"a", "b", "c", "d"}, nil, WaitBootResult{PostCode: "d"}, 4},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			calls := 0
			var timers []time.Duration
			var trace []string
			env.SetOnTimerScheduledListener(func(_ string, d time.Duration) {
				timers = append(timers, d)
				trace = append(trace, "sleep "+d.String())
			})
			post := func(workflow.Context) (string, error) {
				i := calls
				trace = append(trace, "post")
				calls++
				if tt.failures[i] {
					return "", fmt.Errorf("temporary")
				}
				return tt.posts[i], nil
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (*WaitBootResult, error) {
				return WaitBoot(ctx, BootOptions{TargetPost: "ready"}, post)
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var got WaitBootResult
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatal(err)
			}
			if got != tt.want || calls != tt.calls {
				t.Fatalf("result=%+v calls=%d", got, calls)
			}
			var wantTrace []string
			for range tt.calls {
				wantTrace = append(wantTrace, "sleep 5m0s", "post")
			}
			if !reflect.DeepEqual(trace, wantTrace) {
				t.Fatalf("trace=%v want=%v", trace, wantTrace)
			}
			if len(timers) != calls {
				t.Fatalf("timers=%v calls=%d", timers, calls)
			}
			for _, d := range timers {
				if d != 5*time.Minute {
					t.Fatalf("timer=%v", d)
				}
			}
		})
	}
}

func TestHostBootRecoveryEnsureBootCharacterization(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name                             string
		waitError, resetError            bool
		wantCalls, wantReset, wantTimers int
	}{
		{"retry stuck", false, false, 3, 2, 2}, {"wait errors skip restart", true, false, 3, 0, 0}, {"restart errors skip delay", false, true, 3, 2, 0},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			calls, resets, timers := 0, 0, 0
			var trace []string
			env.SetOnTimerScheduledListener(func(_ string, d time.Duration) {
				if d != 30*time.Second {
					t.Errorf("delay=%v", d)
				}
				timers++
				trace = append(trace, "sleep "+d.String())
			})
			wait := func(_ workflow.Context, a BootOptions) (*WaitBootResult, error) {
				calls++
				trace = append(trace, "wait")
				if a.MaxPolls != 4 || a.PollInterval != 5*time.Minute || a.TargetPost != "ready" {
					t.Errorf("defaults=%+v", a)
				}
				if tt.waitError {
					return nil, fmt.Errorf("wait failed")
				}
				return &WaitBootResult{PostCode: "aa", StuckDetected: true}, nil
			}
			restart := func(workflow.Context) error {
				resets++
				trace = append(trace, "ForceRestart")
				if tt.resetError {
					return fmt.Errorf("reset failed")
				}
				return nil
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) (*EnsureBootResult, error) {
				return EnsureBoot(ctx, EnsureBootOptions{BootOptions: BootOptions{TargetPost: "ready"}}, wait, restart)
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			var got EnsureBootResult
			if err := env.GetWorkflowResult(&got); err != nil {
				t.Fatal(err)
			}
			wantTrace := []string{"wait"}
			for range 2 {
				if !tt.waitError {
					wantTrace = append(wantTrace, "ForceRestart")
					if !tt.resetError {
						wantTrace = append(wantTrace, "sleep 30s")
					}
				}
				wantTrace = append(wantTrace, "wait")
			}
			if !reflect.DeepEqual(trace, wantTrace) {
				t.Fatalf("trace=%v want=%v", trace, wantTrace)
			}
			if got.Booted || got.Attempts != 3 || calls != tt.wantCalls || resets != tt.wantReset || timers != tt.wantTimers {
				t.Fatalf("got=%+v calls=%d resets=%d timers=%d", got, calls, resets, timers)
			}
		})
	}
}

func TestHostBootRecoveryLoginAndShutdownCharacterization(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		result  *command.ExecuteCommandResult
		err     error
		wantErr string
	}{
		{"nil response", nil, nil, ""}, {"clean", &command.ExecuteCommandResult{}, nil, ""}, {"connection dropped", nil, fmt.Errorf("Connection RESET by peer"), ""}, {"shutdown in progress", &command.ExecuteCommandResult{ExitCode: 1, Stderr: "shutdown underway"}, nil, ""}, {"command failed", &command.ExecuteCommandResult{ExitCode: 2, Stderr: "denied"}, nil, "graceful shutdown failed with exit code 2: denied"}, {"other error", nil, fmt.Errorf("denied"), "failed to initiate graceful shutdown: denied"},
	} {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			executor := hostPreparationCommandExecutor(func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				if a.Command != "sudo" || !reflect.DeepEqual(a.Args, []string{"shutdown", "-h", "now"}) {
					t.Errorf("command=%+v", a)
				}
				return tt.result, tt.err
			})
			env.ExecuteWorkflow(func(ctx workflow.Context) (*GracefulShutdownResult, error) {
				return GracefulShutdown(ctx, executor, "node-1")
			})
			err := env.GetWorkflowError()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error=%v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got GracefulShutdownResult
			if err := env.GetWorkflowResult(&got); err != nil || !got.Initiated {
				t.Fatalf("result=%+v err=%v", got, err)
			}
		})
	}
	t.Run("login retry order", func(t *testing.T) {
		t.Parallel()
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		calls, timers := 0, 0
		var trace []string
		env.SetOnTimerScheduledListener(func(_ string, d time.Duration) {
			timers++
			trace = append(trace, "sleep "+d.String())
			if d != time.Minute {
				t.Errorf("interval=%v", d)
			}
		})
		executor := hostPreparationCommandExecutor(func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
			calls++
			trace = append(trace, a.Command)
			if a.Command != "id" {
				t.Errorf("command=%+v", a)
			}
			if calls == 1 {
				return nil, nil
			}
			if calls == 2 {
				return nil, fmt.Errorf("unreachable")
			}
			return &command.ExecuteCommandResult{}, nil
		})
		env.ExecuteWorkflow(func(ctx workflow.Context) (*WaitForLoginResult, error) {
			return WaitForLogin(ctx, executor, func() string { return "node-1" }, LoginOptions{MaxAttempts: 3})
		})
		if !reflect.DeepEqual(trace, []string{"id", "sleep 1m0s", "id", "sleep 1m0s", "id"}) {
			t.Fatalf("trace=%v", trace)
		}
		var got WaitForLoginResult
		if err := env.GetWorkflowResult(&got); err != nil || !got.LoginAvailable || got.Attempts != 3 || timers != 2 {
			t.Fatalf("result=%+v timers=%d err=%v", got, timers, err)
		}
	})
	t.Run("login exhausted", func(t *testing.T) {
		t.Parallel()
		env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
		calls, timers := 0, 0
		var trace []string
		env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { timers++; trace = append(trace, "sleep "+d.String()) })
		executor := hostPreparationCommandExecutor(func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
			calls++
			trace = append(trace, "id")
			return &command.ExecuteCommandResult{ExitCode: 1}, nil
		})
		env.ExecuteWorkflow(func(ctx workflow.Context) (*WaitForLoginResult, error) {
			return WaitForLogin(ctx, executor, func() string { return "" }, LoginOptions{MaxAttempts: 2})
		})
		if !reflect.DeepEqual(trace, []string{"id", "sleep 1m0s", "id"}) {
			t.Fatalf("trace=%v", trace)
		}
		var got WaitForLoginResult
		if err := env.GetWorkflowResult(&got); err != nil || got.LoginAvailable || got.Attempts != 2 || calls != 2 || timers != 1 {
			t.Fatalf("result=%+v calls=%d timers=%d err=%v", got, calls, timers, err)
		}
	})
}

func TestHostBootRecoveryEnhancedPowerCharacterization(t *testing.T) {
	t.Parallel()
	for _, version := range []workflow.Version{workflow.DefaultVersion, 1, 2} {
		for _, initial := range []string{"On", "Off"} {
			for _, login := range []bool{false, true} {
				version, initial, login := version, initial, login
				t.Run(fmt.Sprintf("version=%d/initial=%s/login=%t", version, initial, login), func(t *testing.T) {
					t.Parallel()
					env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
					env.OnGetVersion("enhanced_power_cycle_wait_for_response", workflow.DefaultVersion, workflow.Version(2)).Return(version)
					var trace []string
					env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { trace = append(trace, "sleep "+d.String()) })
					e := &hostWaitExecutor{hostPreparationExecutor: &hostPreparationExecutor{execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
						if a.NodeID != "node-1" || a.Command != "cat" || !reflect.DeepEqual(a.Args, []string{"/proc/uptime"}) {
							t.Errorf("command=%+v", a)
						}
						trace = append(trace, "uptime")
						return &command.ExecuteCommandResult{Stdout: "0.1 0.1"}, nil
					}}, wait: func(_ workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
						if a != (command.WaitForResponseArgs{NodeID: "node-1", PollInterval: time.Minute, MaxDuration: 20 * time.Minute}) {
							t.Errorf("wait args=%+v", a)
						}
						trace = append(trace, "wait-response")
						return &command.WaitForResponseResult{Reachable: true, Attempts: 1}, nil
					}}
					operations := PowerCycleOperations{}
					states := []string{initial, "On"}
					if initial == "On" {
						states = []string{"On", "Off", "On"}
					}
					reads := 0
					operations.Read = func(workflow.Context) (*GetPowerStateResult, error) {
						state := states[reads]
						reads++
						trace = append(trace, "read "+state)
						return &GetPowerStateResult{State: state}, nil
					}
					operations.Set = func(_ workflow.Context, state string) error {
						trace = append(trace, state)
						return nil
					}
					operations.LegacyLogin = func(workflow.Context) (*WaitForLoginResult, error) {
						trace = append(trace, "legacy-login")
						return &WaitForLoginResult{LoginAvailable: true, Attempts: 1}, nil
					}
					env.ExecuteWorkflow(func(ctx workflow.Context) (*EnhancedPowerCycleResult, error) {
						return EnhancedPowerCycle(ctx, e, func() string { return "node-1" }, func() bool { return login }, operations)
					})
					if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
						t.Fatalf("workflow error=%v", env.GetWorkflowError())
					}
					var got EnhancedPowerCycleResult
					if err := env.GetWorkflowResult(&got); err != nil {
						t.Fatal(err)
					}
					want := EnhancedPowerCycleResult{Outcome: OutcomePoweredOn, InitialPowerState: initial, FinalPowerState: "On", BootAttempts: 1, Message: "Power cycle complete (login not verified)"}
					if login {
						want.Outcome = OutcomeNodeOnline
						want.LoginAvailable = true
						want.Message = "Power cycle complete, node online"
					}
					if got != want {
						t.Fatalf("got=%+v want=%+v", got, want)
					}
					wantTrace := []string{"read " + initial}
					if initial == "On" {
						wantTrace = append(wantTrace, "ForceOff", "sleep 5m0s", "read Off")
					}
					wantTrace = append(wantTrace, "On", "sleep 5m0s", "read On", "sleep 20m0s")
					if login {
						if version == workflow.DefaultVersion {
							wantTrace = append(wantTrace, "legacy-login")
						} else {
							wantTrace = append(wantTrace, "wait-response")
							if version == 2 {
								wantTrace = append(wantTrace, "uptime")
							}
						}
					}
					if !reflect.DeepEqual(trace, wantTrace) {
						t.Fatalf("trace=%v want=%v", trace, wantTrace)
					}
				})
			}
		}
	}
}

func TestHostBootRecoveryDefaultLoginCount(t *testing.T) {
	t.Parallel()
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var trace []string
	env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { trace = append(trace, "sleep "+d.String()) })
	executor := hostPreparationCommandExecutor(func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
		trace = append(trace, "id")
		return &command.ExecuteCommandResult{ExitCode: 1}, nil
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) (*WaitForLoginResult, error) {
		return WaitForLogin(ctx, executor, func() string { return "" }, LoginOptions{})
	})
	if !env.IsWorkflowCompleted() || env.GetWorkflowError() != nil {
		t.Fatalf("workflow error=%v", env.GetWorkflowError())
	}
	var got WaitForLoginResult
	if err := env.GetWorkflowResult(&got); err != nil || got.LoginAvailable || got.Attempts != 20 {
		t.Fatalf("result=%+v error=%v", got, err)
	}
	want := []string{"id"}
	for range 19 {
		want = append(want, "sleep 1m0s", "id")
	}
	if !reflect.DeepEqual(trace, want) {
		t.Fatalf("trace=%v want=%v", trace, want)
	}
}
