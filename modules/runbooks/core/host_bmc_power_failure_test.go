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
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
)

func TestPublicBMCPowerCancellation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		cancelAt time.Duration
		want     []string
		prefix   string
	}{
		{"cold", time.Microsecond, []string{"cold"}, "failed to sleep after BMC reset:"},
		{"cycle recovery", time.Microsecond, []string{"cold"}, "failed to sleep after BMC reset:"},
		{"cycle before off", time.Second, []string{"cold", "off", "on", "wait"}, "failed to poll for reboot: failed to wait for node response:"},
		{"cycle before on", 3 * time.Second, []string{"cold", "off", "on", "wait"}, "failed to poll for reboot: failed to wait for node response:"},
		{"reset", time.Second, []string{"reset"}, "failed to wait for reboot:"},
		{"online", time.Second, []string{"info"}, "failed to sleep during BMC online poll:"},
		{"legacy poll", time.Second, []string{"echo"}, "sleep interrupted:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var cancel workflow.CancelFunc
			var trace []string
			e := &bmcPowerExecutor{execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				name := a.Command
				if name == "sudo" {
					name = a.Args[len(a.Args)-1]
				}
				trace = append(trace, name)
				exit := 0
				if name == "info" || name == "echo" {
					exit = 1
				}
				return &command.ExecuteCommandResult{ExitCode: exit}, nil
			}, wait: func(ctx workflow.Context, _ command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
				trace = append(trace, "wait")
				return nil, ctx.Err()
			}}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx, cancel = workflow.WithCancel(ctx)
				env.RegisterDelayedCallback(func() { cancel() }, tc.cancelAt)

				var r any
				var err error
				switch tc.name {
				case "legacy poll":
					r, err = PollRebootLegacy(ctx, e, func() string { return "node-1" }, publicRebootOptions(2*time.Second, 2))
				case "online":
					online, onlineErr := VerifyBMCOnline(ctx, e, publicBMCInvocation("info"), 0, 0)
					err = onlineErr
					r = publicBMCResult(online, onlineErr)
				default:
					op := strings.Fields(tc.name)[0]
					r, err = publicBMCOperation(ctx, e, op)
				}
				if err == nil || !strings.HasPrefix(err.Error(), tc.prefix) || !reflect.ValueOf(r).IsNil() {
					t.Errorf("result=%v err=%v want prefix=%s", r, err, tc.prefix)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(trace, tc.want) {
				t.Errorf("post-cancellation commands=%v want=%v", trace, tc.want)
			}
		})
	}
}

func TestPublicBMCPowerCommandFailures(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"cold", "reset", "cycle"} {
		for _, step := range []string{"cold", "off", "on", "reset"} {
			if op == "cold" && step != "cold" || op == "reset" && step != "reset" || op == "cycle" && step == "reset" {
				continue
			}
			for _, transport := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/transport=%v", op, step, transport), func(t *testing.T) {
					env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
					sentinel := errors.New("transport")
					var trace []string
					var timers []time.Duration
					env.SetOnTimerScheduledListener(func(_ string, d time.Duration) { timers = append(timers, d) })
					e := &bmcPowerExecutor{execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
						last := a.Args[len(a.Args)-1]
						trace = append(trace, last)
						if last == step {
							if transport {
								return nil, sentinel
							}
							return &command.ExecuteCommandResult{ExitCode: 7}, nil
						}
						return &command.ExecuteCommandResult{}, nil
					}, wait: func(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
						t.Error("wait after failed command")
						return nil, sentinel
					}}
					env.ExecuteWorkflow(func(ctx workflow.Context) error {
						r, err := publicBMCOperation(ctx, e, op)
						want := "chassis power " + step + " failed"
						if step == "cold" {
							want = "mc reset cold failed"
						}
						if step == "reset" {
							want = "chassis power reset failed with exit code 7"
						}
						if transport {
							want = "transport"
							if op == "reset" {
								want = "failed to execute power reset command: transport"
							}
						}
						if err == nil || err.Error() != want || !reflect.ValueOf(r).IsNil() {
							t.Errorf("result=%v err=%v want=%s", r, err, want)
						}
						if transport && !errors.Is(err, sentinel) {
							t.Error("cause lost")
						}
						return nil
					})
					if err := env.GetWorkflowError(); err != nil {
						t.Fatal(err)
					}
					want := []string{step}
					var wantTimers []time.Duration
					if op == "cycle" && step != "cold" {
						want = []string{"cold", "off"}
						wantTimers = []time.Duration{time.Millisecond, 2 * time.Second}
						if step == "on" {
							want = append(want, "on")
							wantTimers = append(wantTimers, 2*time.Second)
						}
					}
					if !reflect.DeepEqual(trace, want) || !reflect.DeepEqual(timers, wantTimers) {
						t.Errorf("trace=%v timers=%v want=%v/%v", trace, timers, want, wantTimers)
					}
				})
			}
		}
	}
}

func TestPublicBMCPowerPollFailureMatrix(t *testing.T) {
	t.Parallel()
	for _, version := range []workflow.Version{1, 2} {
		for _, mode := range []string{"wait error", "unreachable", "uptime error", "uptime exit", "uptime empty", "uptime parse", "uptime equal", "uptime recent", "uptime stale"} {
			t.Run(fmt.Sprintf("v%d/%s", version, mode), func(t *testing.T) {
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				env.OnGetVersion("poll_reboot_wait_for_response", workflow.DefaultVersion, workflow.Version(2)).Return(version)
				calls, waits := 0, 0
				sentinel := errors.New("transport")
				e := &bmcPowerExecutor{wait: func(_ workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
					waits++
					want := command.WaitForResponseArgs{NodeID: "node-1", PollInterval: 2 * time.Second, MaxDuration: 6 * time.Second}
					if !reflect.DeepEqual(a, want) {
						t.Errorf("wait=%+v want=%+v", a, want)
					}
					if mode == "wait error" {
						return nil, sentinel
					}
					return &command.WaitForResponseResult{Reachable: mode != "unreachable"}, nil
				}, execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					calls++
					want := command.ExecuteCommandArgs{NodeID: "node-1", Command: "cat", Args: []string{"/proc/uptime"}}
					if !reflect.DeepEqual(a, want) {
						t.Errorf("uptime=%+v", a)
					}
					switch mode {
					case "uptime error":
						return nil, sentinel
					case "uptime exit":
						return &command.ExecuteCommandResult{ExitCode: 8, Stderr: "denied"}, nil
					case "uptime empty":
						return &command.ExecuteCommandResult{Stdout: " \n"}, nil
					case "uptime parse":
						return &command.ExecuteCommandResult{Stdout: "bad 0"}, nil
					case "uptime equal":
						return &command.ExecuteCommandResult{Stdout: "60 0"}, nil
					case "uptime stale":
						return &command.ExecuteCommandResult{Stdout: "61 0"}, nil
					default:
						return &command.ExecuteCommandResult{Stdout: "59 0"}, nil
					}
				}}

				env.ExecuteWorkflow(func(ctx workflow.Context) error {
					r, err := PollReboot(ctx, e, func() string { return "node-1" }, publicRebootOptions(2*time.Second, 3), func() time.Time { return workflow.Now(ctx).Add(-time.Minute) })
					if mode == "wait error" {
						if r != nil || err == nil || err.Error() != "failed to wait for node response: transport" || !errors.Is(err, sentinel) {
							t.Errorf("result=%v err=%v", r, err)
						}
					} else {
						want := &PollRebootResult{Reachable: mode != "unreachable", RebootConfirmed: mode != "unreachable" && (version == 1 || mode == "uptime recent")}
						if err != nil || !reflect.DeepEqual(r, want) {
							t.Errorf("result=%v err=%v want=%v", r, err, want)
						}
					}
					return nil
				})
				if err := env.GetWorkflowError(); err != nil {
					t.Fatal(err)
				}
				want := 0
				if version == 2 && mode != "unreachable" && mode != "wait error" {
					want = 1
				}
				if calls != want || waits != 1 {
					t.Errorf("calls/waits=%d/%d want=%d/1", calls, waits, want)
				}
				env.AssertExpectations(t)
			})
		}
	}
}

// These unchecked nil responses panic in the parent. Extraction must not invent a
// successful result or a new error contract for a dependency violating that contract.
func TestPublicBMCPowerNilDependencyResults(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"password lookup", "password reset", "password enable", "cold", "reset", "cycle off", "cycle on", "legacy poll", "wait v1", "wait v2", "uptime"} {
		t.Run(mode, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			if mode == "wait v1" {
				env.OnGetVersion("poll_reboot_wait_for_response", workflow.DefaultVersion, workflow.Version(2)).Return(workflow.Version(1))
			}
			calls := 0
			panicked := false
			e := &bmcPowerExecutor{execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				calls++
				nilAt := 1
				switch mode {
				case "password reset", "cycle off":
					nilAt = 2
				case "password enable", "cycle on":
					nilAt = 3
				}
				if calls == nilAt {
					return nil, nil
				}
				return &command.ExecuteCommandResult{Stdout: "7"}, nil
			}, wait: func(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
				if mode == "uptime" {
					return &command.WaitForResponseResult{Reachable: true}, nil
				}
				return nil, nil
			}}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				defer func() {
					if recover() != nil {
						panicked = true
					}
				}()

				switch {
				case strings.HasPrefix(mode, "password"):
					_ = ResetBMCPassword(ctx, e, command.ExecuteCommandArgs{Command: "lookup"}, publicPasswordInvocation("reset"), publicPasswordInvocation("enable"))
				case mode == "legacy poll":
					_, _ = PollRebootLegacy(ctx, e, func() string { return "node-1" }, publicRebootOptions(time.Second, 2))
				case strings.HasPrefix(mode, "wait") || mode == "uptime":
					_, _ = PollReboot(ctx, e, func() string { return "node-1" }, publicRebootOptions(time.Second, 2), func() time.Time { return workflow.Now(ctx) })
				default:
					_, _ = publicBMCOperation(ctx, e, strings.Fields(mode)[0])
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !panicked {
				t.Error("nil dependency result was normalized")
			}
		})
	}
}

func TestPublicBMCPowerUptimeErrorDetails(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, output, want string
		exit               int
		transport          bool
	}{
		{name: "transport", transport: true, want: "failed to read /proc/uptime: transport"},
		{name: "exit", exit: 8, want: "cat /proc/uptime exited with code 8: denied"},
		{name: "empty", want: `unexpected /proc/uptime output: ""`},
		{name: "parse", output: "bad 0", want: `failed to parse /proc/uptime "bad": strconv.ParseFloat: parsing "bad": invalid syntax`},
		{name: "equal", output: "60 0", want: "uptime 1m0s is not less than time since reboot was issued (1m0s): reboot may not have occurred"},
		{name: "recent", output: "59 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			sentinel := errors.New("transport")
			e := &bmcPowerExecutor{execute: func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				if tc.transport {
					return nil, sentinel
				}
				return &command.ExecuteCommandResult{Stdout: tc.output, ExitCode: tc.exit, Stderr: "denied"}, nil
			}}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				err := VerifyRebootUptime(ctx, e, "node-1", workflow.Now(ctx).Add(-time.Minute))
				got := ""
				if err != nil {
					got = err.Error()
				}
				if got != tc.want {
					t.Errorf("error=%q want=%q", got, tc.want)
				}
				if tc.transport && !errors.Is(err, sentinel) {
					t.Error("cause lost")
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// These fixtures supply public invocations; private credential and host selection
// contracts remain covered by the adapter characterization tests.
type bmcPowerExecutor struct {
	*commandtest.MockCommandExecutor
	execute func(workflow.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error)
	wait    func(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error)
}

func (e *bmcPowerExecutor) ExecuteCommand(ctx workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	return e.execute(ctx, a)
}

func (e *bmcPowerExecutor) WaitForResponse(ctx workflow.Context, a command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return e.wait(ctx, a)
}

func publicBMCInvocation(operation string) func() command.ExecuteCommandArgs {
	return func() command.ExecuteCommandArgs {
		return command.ExecuteCommandArgs{Command: "sudo", Args: []string{operation}}
	}
}

func publicPasswordInvocation(operation string) func(string) command.ExecuteCommandArgs {
	return func(id string) command.ExecuteCommandArgs {
		return command.ExecuteCommandArgs{Command: operation, Args: []string{id}}
	}
}

func publicRebootOptions(interval time.Duration, count int) RebootOptions {
	return RebootOptions{PollInterval: func() time.Duration { return interval }, PollCount: func(workflow.Context) int { return count }}
}

func publicBMCResult(success bool, err error) *bool {
	if err != nil {
		return nil
	}
	return &success
}

func publicBMCOperation(ctx workflow.Context, e command.CommandExecutor, op string) (*bool, error) {
	flags := &publicBMCFlags{}
	reset := func(ctx workflow.Context) error {
		return ResetBMC(ctx, e, func(workflow.Context) {}, func(workflow.Context) (command.ExecuteCommandArgs, error) { return publicBMCInvocation("cold")(), nil }, func() time.Duration { return time.Millisecond })
	}
	poll := func(ctx workflow.Context, issued time.Time) (*PollRebootResult, error) {
		return PollReboot(ctx, e, func() string { return "node-1" }, publicRebootOptions(time.Second, 2), func() time.Time { return issued })
	}
	var success bool
	var err error
	switch op {
	case "cold":
		err = reset(ctx)
		success = err == nil
	case "cycle":
		success, err = CyclePower(ctx, e, flags, reset, func(workflow.Context) (PowerCyclePlan, error) {
			return PowerCyclePlan{Off: publicBMCInvocation("off"), On: publicBMCInvocation("on"), Wait: func() time.Duration { return 2 * time.Second }}, nil
		}, poll)
	case "reset":
		success, err = ResetPower(ctx, e, flags, func(workflow.Context) (PowerResetPlan, error) {
			return PowerResetPlan{Command: publicBMCInvocation("reset"), Wait: func() time.Duration { return 2 * time.Second }}, nil
		}, func(workflow.Context) {}, poll)
	default:
		panic(op)
	}
	return publicBMCResult(success, err), err
}

type publicBMCFlags struct{ *featureflags.MockFeatureFlags }

func (*publicBMCFlags) PollUntilFlagDisabled(workflow.Context, string) error { return nil }

func TestPublicBMCPowerPasswordStrictSequence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, output string
		fail         int
		transport    bool
		exit         int
		want         string
		calls        int
	}{
		{name: "trimmed numeric account", output: " 7\n", calls: 3},
		{name: "lookup exit ignored", output: "7", fail: 1, exit: 9, calls: 3},
		{name: "empty account", want: "PW Reset: Failed to read BMC account user ID", calls: 1},
		{name: "whitespace account", output: " \n\t", want: "PW Reset: Failed to read BMC account user ID", calls: 1},
		{name: "lookup transport", fail: 1, transport: true, want: "executing ipmitool command: transport", calls: 1},
		{name: "reset transport", output: "7", fail: 2, transport: true, want: "executing ipmitool command: transport", calls: 2},
		{name: "enable transport", output: "7", fail: 3, transport: true, want: "executing ipmitool command: transport", calls: 3},
		{name: "reset exit", output: "7", fail: 2, exit: 1, want: "PW Reset: Failed to set BMC account password", calls: 2},
		{name: "enable exit", output: "7", fail: 3, exit: 1, want: "PW Reset: Failed to enable BMC account", calls: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			calls := 0
			sentinel := errors.New("transport")
			want := []command.ExecuteCommandArgs{
				{Command: "lookup"}, {Command: "reset", Args: []string{"7"}}, {Command: "enable", Args: []string{"7"}},
			}
			e := &bmcPowerExecutor{execute: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				if calls >= tc.calls || !reflect.DeepEqual(a, want[calls]) {
					t.Errorf("unexpected command %d: %+v", calls, a)
					return nil, errors.New("unexpected command")
				}
				calls++
				if calls == tc.fail && tc.transport {
					return nil, sentinel
				}
				r := &command.ExecuteCommandResult{Stdout: tc.output}
				if calls == tc.fail {
					r.ExitCode = tc.exit
				}
				return r, nil
			}}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				err := ResetBMCPassword(ctx, e, command.ExecuteCommandArgs{Command: "lookup"}, publicPasswordInvocation("reset"), publicPasswordInvocation("enable"))
				got := ""
				if err != nil {
					got = err.Error()
				}
				if got != tc.want {
					t.Errorf("error=%q want=%q", got, tc.want)
				}
				if tc.transport && !errors.Is(err, sentinel) {
					t.Errorf("transport cause lost: %v", err)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if calls != tc.calls {
				t.Errorf("calls=%d want=%d", calls, tc.calls)
			}
		})
	}
}
