// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// Capture results in the workflow so opaque invalid JSON and error identity are
// checked before the test environment serializes the return value.
func TestHostHealthTriageOutputBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, raw       string
		exit            int
		status, message string
		evidence        bool
	}{
		{"opaque fields", " {\"checks_count\":2,\"opaque\": [1, {\"x\":true}]} \n", 0, "PASS", "Healthcheck Passed", true},
		{"invalid", `!`, 0, "FAIL", "Decoding healthcheck output json: invalid character '!' looking for beginning of value", false},
		{"nonzero skips decode", `!`, 7, "FAIL", "command error", false},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var got *HealthCheckResult
			var observed error
			var invocations []command.ExecuteCommandArgs
			m := &Module{command: &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
				invocations = append(invocations, a)
				return &command.ExecuteCommandResult{Stdout: tc.raw, Stderr: " \ncommand error \t", ExitCode: tc.exit}, nil
			}}}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				got, observed = healthCheckProdRunbook(ctx, m, &HealthCheckArgs{config: &ClusterConfig{HealthCheckScriptPath: "/opt/operator/health.py"}, nodeID: "node-1"})
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if observed != nil || got == nil || got.Results == nil {
				t.Fatalf("result=%+v error=%v", got, observed)
			}
			want := &ResultsReport{Result: tc.status, Category: "HEALTH", Message: tc.message, ExitCode: tc.exit}
			if tc.evidence {
				want.TestOutput = &TestOutput{ResultType: HealthCheck, Result: json.RawMessage(tc.raw)}
			}
			if !reflect.DeepEqual(got.Results, want) {
				t.Fatalf("result=%+v want=%+v", got.Results, want)
			}
			expected := []command.ExecuteCommandArgs{{NodeID: "node-1", Command: "sudo", Args: []string{"/opt/operator/health.py", "-v", "--no-slurm"}, Timeout: 20 * time.Minute}}
			if !reflect.DeepEqual(invocations, expected) {
				t.Fatalf("commands=%+v want=%+v", invocations, expected)
			}
		})
	}
}

func TestHostHealthTriageFlagBoundary(t *testing.T) {
	t.Parallel()
	for _, version := range []workflow.Version{workflow.DefaultVersion, 1, 2} {
		for _, mode := range []string{"nil flags", "off", "on", "error", "direct"} {
			version := version
			mode := mode
			t.Run(fmt.Sprintf("version=%d/%s", version, mode), func(t *testing.T) {
				t.Parallel()
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				env.OnGetVersion("healthcheck-via-ssh", workflow.DefaultVersion, workflow.Version(2)).Return(version)
				sentinel := errors.New("flag unavailable")
				flags := &healthCheckFeatureFlags{enabled: mode == "on", err: nil}
				if mode == "error" {
					flags.err = sentinel
				}
				m := &Module{featureFlags: flags, healthCheckScriptPath: "/opt/operator/health.py"}
				if mode == "nil flags" {
					m.featureFlags = nil
				}
				calls := 0
				m.command = &mockCommandModule{executeCommandFunc: func(_ workflow.Context, a command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					calls++
					if a.Timeout != 20*time.Minute || a.Args[0] != "/opt/operator/health.py" {
						t.Errorf("default invocation=%+v", a)
					}
					return &command.ExecuteCommandResult{Stdout: `{"checks_count":1}`}, nil
				}}
				got, err := executeHealthBoundary(t, env, func(ctx workflow.Context) (*HealthCheckResult, error) {
					return healthCheckProdRunbook(ctx, m, &HealthCheckArgs{config: &ClusterConfig{}, nodeID: "node-1", directSSH: mode == "direct"})
				})
				direct := version == 2 || mode == "direct" || mode == "on"
				wantFlags := 0
				if version != 2 && mode != "direct" && mode != "nil flags" {
					wantFlags = 1
				}
				if flags.callCount != wantFlags {
					t.Errorf("flag calls=%d want=%d", flags.callCount, wantFlags)
				}
				if wantFlags > 0 && !reflect.DeepEqual(flags.names, []string{"healthcheck_via_ssh"}) {
					t.Errorf("flags=%v", flags.names)
				}
				if direct {
					if err != nil || got == nil || calls != 1 {
						t.Fatalf("result=%+v calls=%d err=%v", got, calls, err)
					}
				} else if got != nil || calls != 0 || err == nil || err.Error() != "wfrun-based health check is no longer supported" || reflect.TypeOf(err).String() != "*errors.errorString" || errors.Is(err, sentinel) {
					t.Fatalf("legacy result=%+v calls=%d err=(%T) %v", got, calls, err, err)
				}
			})
		}
	}
}

func executeHealthBoundary(t *testing.T, env *testsuite.TestWorkflowEnvironment, run func(workflow.Context) (*HealthCheckResult, error)) (*HealthCheckResult, error) {
	t.Helper()
	var result *HealthCheckResult
	var observed error
	env.ExecuteWorkflow(func(ctx workflow.Context) error { result, observed = run(ctx); return nil })
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	return result, observed
}

func TestHostHealthTriageEvidenceBoundary(t *testing.T) {
	t.Parallel()
	// Policy tests cover the decision matrix; these cases check that converting
	// observations preserves the original evidence.
	for _, tc := range []struct{ first, second string }{
		{"pass", "nil result"},
		{"fail", "pass"},
		{"fail", "fail"},
		{"nil result", "pass"},
		{"nil report", "pass"},
		{"nil evidence", "pass no evidence"},
	} {
		first, second := tc.first, tc.second
		t.Run(first+"/"+second, func(t *testing.T) {
			t.Parallel()
			initial := &TestOutput{ResultType: HealthCheck, Result: json.RawMessage("opaque initial \n")}
			retry := &TestOutput{ResultType: HealthCheck, Result: json.RawMessage("opaque retry \t")}
			makeResult := func(kind string, e *TestOutput) *HealthCheckResult {
				if kind == "nil result" {
					return nil
				}
				if kind == "nil report" {
					return &HealthCheckResult{}
				}
				r := &ResultsReport{Result: "FAIL"}
				if kind == "pass" || kind == "pass no evidence" {
					r.Result = "PASS"
				}
				if kind == "pass" || kind == "fail" {
					r.TestOutput = e
				}
				return &HealthCheckResult{Results: r}
			}
			calls, resets := 0, 0
			m := &Module{}
			m.healthCheckImpl = func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
				calls++
				if calls == 1 {
					return makeResult(first, initial), nil
				}
				return makeResult(second, retry), nil
			}
			m.powerResetNodeImpl = func(workflow.Context, *Module, *PowerResetNodeArgs) (*PowerResetNodeResult, error) {
				resets++
				return &PowerResetNodeResult{Success: true}, nil
			}
			got, err := executeTriageWorkflow(t, func(ctx workflow.Context) (*TriageAttemptHealthcheckResult, error) {
				return triageAttemptHealthcheckProdRunbook(ctx, m, &TriageAttemptHealthcheckArgs{})
			})
			success := first == "pass" || second == "pass" || second == "pass no evidence"
			want := []*TestOutput{}
			if first == "pass" || first == "fail" {
				want = append(want, initial)
			}
			if first != "pass" && (second == "pass" || second == "fail") {
				if success {
					want = []*TestOutput{retry}
				} else {
					want = append([]*TestOutput{retry}, want...)
				}
			}
			wantCalls, wantResets := 2, 1
			if first == "pass" {
				wantCalls, wantResets = 1, 0
			}
			if err != nil || got == nil || got.Success != success || !reflect.DeepEqual(got.TestOutputs, want) || calls != wantCalls || resets != wantResets {
				t.Fatalf("got=%+v err=%v calls=%d resets=%d want outputs=%v", got, err, calls, resets, want)
			}
			for i, v := range want {
				if got.TestOutputs[i] != v {
					t.Error("evidence pointer changed")
				}
			}
		})
	}
}

func TestHostHealthTriageSuiteNilBoundary(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"disabled", "nil evidence", "evidence"} {
		mode := mode
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			evidence := &TestOutput{ResultType: HealthCheck, Result: json.RawMessage("opaque")}
			c := &ClusterConfig{FeatureFlags: []string{FeatureFlagHealthcheck}}
			if mode == "disabled" {
				c.FeatureFlags = nil
			}
			calls := 0
			m := &Module{healthCheckImpl: func(workflow.Context, *Module, *HealthCheckArgs) (*HealthCheckResult, error) {
				calls++
				switch mode {
				case "evidence":
					return &HealthCheckResult{Results: &ResultsReport{Result: "PASS", TestOutput: evidence}}, nil
				}
				return &HealthCheckResult{Results: &ResultsReport{Result: "PASS"}}, nil
			}}
			var got *TestSuiteHealthValidationResult
			var panicValue any
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				defer func() { panicValue = recover() }()
				var err error
				got, err = testSuiteHealthValidationImpl(ctx, m, &TestSuiteHealthValidationArgs{config: c})
				return err
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			want := []*TestOutput{nil}
			if mode == "disabled" {
				want = []*TestOutput{}
			}
			if mode == "evidence" {
				want = []*TestOutput{evidence}
			}
			wantCalls := 1
			if mode == "disabled" {
				wantCalls = 0
			}
			if panicValue != nil || got == nil || !got.Healthy || !reflect.DeepEqual(got.TestOutputs, want) || calls != wantCalls {
				t.Fatalf("result=%+v panic=%v calls=%d", got, panicValue, calls)
			}
		})
	}
}
