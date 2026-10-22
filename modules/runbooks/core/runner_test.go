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
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func TestExecuteRunnerSuppliedCommand(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		attempts int
		cancel   bool
		terminal bool
	}{
		{name: "retry then succeed", attempts: 3},
		{name: "single attempt", attempts: 1},
		{name: "cancellation during backoff", attempts: 3, cancel: true},
		{name: "terminal evaluator error", attempts: 3, terminal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			invocation := command.ExecuteCommandArgs{NodeID: "node-1", Command: "/operator/bin/diagnostic", Args: []string{"run", `--message="two words"`}, Environment: map[string]string{"TOKEN": "{secret:OPERATOR_TOKEN}"}, Timeout: 17 * time.Second}
			raw := &command.ExecuteCommandResult{Stdout: "before\r\n{ \"extension\": 1234567890123456789 }\n", Stderr: "diagnostic details\x00", ExitCode: 0}
			transport := errors.New("transport failed")
			responses := []*commandtest.MockCommandResponse{{Result: raw}}
			if tc.attempts > 1 {
				responses = []*commandtest.MockCommandResponse{{Error: transport}, {Error: transport}, {Result: raw}}
			}
			executor := commandtest.NewSequentialMockCommandExecutor(map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{commandtest.NewMockExecuteCommandArgs(invocation): responses})
			var waits []time.Duration
			var observed *command.ExecuteCommandResult
			var started time.Time
			var elapsed time.Duration
			terminal := errors.New("terminal evaluation failure")
			if tc.cancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				started = workflow.Now(ctx)
				err := ExecuteRunner(ctx, executor, invocation, RunnerRetry{MaxAttempts: tc.attempts, InitialDelay: 2 * time.Second, BackoffFactor: 2},
					func(_ workflow.Context, attempt int, delay time.Duration) { waits = append(waits, delay) },
					func(_ workflow.Context, result *command.ExecuteCommandResult, err error, duration time.Duration, attempt int) (bool, error) {
						if duration != 0 {
							t.Errorf("mock duration=%s", duration)
						}
						if tc.terminal {
							return false, terminal
						}
						if err != nil {
							if err != transport {
								t.Errorf("transport error changed: %v", err)
							}
							return true, nil
						}
						observed = result
						return false, nil
					})
				elapsed = workflow.Now(ctx).Sub(started)
				return err
			})
			err := env.GetWorkflowError()
			if tc.cancel {
				if err == nil || !strings.Contains(err.Error(), "failed to sleep before retry") {
					t.Fatalf("cancellation error=%v", err)
				}
				if executor.GetExecuteCommandCallCount() != 1 {
					t.Fatal("command executed after cancellation")
				}
			} else if tc.terminal {
				if err == nil || !strings.Contains(err.Error(), terminal.Error()) {
					t.Fatalf("terminal error=%v", err)
				}
				if executor.GetExecuteCommandCallCount() != 1 {
					t.Fatal("terminal outcome was retried")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if observed != raw {
					t.Fatal("result or raw output was replaced")
				}
				if tc.attempts > 1 && (!reflect.DeepEqual(waits, []time.Duration{2 * time.Second, 4 * time.Second}) || elapsed != 6*time.Second) {
					t.Fatalf("backoff=%v elapsed=%s", waits, elapsed)
				}
			}
			executor.AssertExecuteCommandCalledWithArgs(t, invocation)
		})
	}
}

func TestExecuteRunnerExhaustion(t *testing.T) {
	t.Parallel()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	invocation := command.ExecuteCommandArgs{Command: "/operator/bin/test"}
	executor := commandtest.NewMockCommandExecutor(nil)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return ExecuteRunner(ctx, executor, invocation, RunnerRetry{MaxAttempts: 2, InitialDelay: time.Second, BackoffFactor: 1}, nil,
			func(workflow.Context, *command.ExecuteCommandResult, error, time.Duration, int) (bool, error) {
				return true, nil
			})
	})
	if err := env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "exhausted all retry attempts") {
		t.Fatalf("exhaustion=%v", err)
	}
	if executor.GetExecuteCommandCallCount() != 2 {
		t.Fatal("incorrect attempt bound")
	}
}

func TestPrepareRunnerSequencing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		valid bool
		fail  string
		want  []string
	}{
		{name: "provisioned", valid: true, want: []string{"check", "setup"}},
		{name: "acquire", want: []string{"check", "acquire", "setup"}},
		{name: "check error", fail: "check", want: []string{"check"}},
		{name: "acquire error", fail: "acquire", want: []string{"check", "acquire"}},
		{name: "setup error", valid: true, fail: "setup", want: []string{"check", "setup"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			var order []string
			failure := errors.New("supplied step failed")
			step := func(name string, path string) error {
				if path != "/operator/bin/test" {
					t.Errorf("path=%q", path)
				}
				order = append(order, name)
				if tc.fail == name {
					return failure
				}
				return nil
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				return PrepareRunner(ctx, "/operator/bin/test",
					func(_ workflow.Context, path string) (bool, error) { return tc.valid, step("check", path) },
					func(_ workflow.Context, path string) error { return step("acquire", path) },
					func(_ workflow.Context, path string) error { return step("setup", path) })
			})
			if !reflect.DeepEqual(order, tc.want) {
				t.Fatalf("steps=%v want %v", order, tc.want)
			}
			err := env.GetWorkflowError()
			if (err != nil) != (tc.fail != "") {
				t.Fatalf("error=%v", err)
			}
			if err != nil && !strings.Contains(err.Error(), failure.Error()) {
				t.Fatal("step error lost")
			}
		})
	}
}

// This path is usable with an operator's CLI and the neutral consumer SDK;
// neither acquisition nor producer-specific result types are needed.
func TestExecuteRunnerOperatorReport(t *testing.T) {
	t.Parallel()
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	invocation := command.ExecuteCommandArgs{Command: "/operator/bin/test", Args: []string{"--report=json"}}
	const complete = ` { "result":"PASS", "retryable":false, "schema":"operator-v1", "extension":{"counter":1234567890123456789} } `
	executor := commandtest.NewSequentialMockCommandExecutor(map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{commandtest.NewMockExecuteCommandArgs(invocation): {
		{Result: &command.ExecuteCommandResult{ExitCode: 1, Stdout: `{"result":"FAIL","retryable":true,"schema":"operator-v1"}`}},
		{Result: &command.ExecuteCommandResult{Stdout: complete}},
	}})
	var parsed *testreport.Report
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return ExecuteRunner(ctx, executor, invocation, RunnerRetry{MaxAttempts: 2, InitialDelay: time.Second, BackoffFactor: 2}, nil,
			func(_ workflow.Context, result *command.ExecuteCommandResult, err error, _ time.Duration, attempt int) (bool, error) {
				if err != nil {
					return false, err
				}
				parsed, err = testreport.Parse([]byte(result.Stdout))
				if err != nil {
					return false, err
				}
				return parsed.Retryable && attempt < 1, nil
			})
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	data, err := parsed.JSON()
	if err != nil || string(data) != complete {
		t.Fatalf("report=%q error=%v", data, err)
	}
	if executor.GetExecuteCommandCallCount() != 2 {
		t.Fatal("retryable report did not retry")
	}
}
