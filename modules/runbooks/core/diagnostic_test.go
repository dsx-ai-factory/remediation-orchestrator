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

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
)

func TestRunDiagnosticEvidenceAndErrorPolicy(t *testing.T) {
	t.Parallel()
	runErr, checkErr, uploadErr := errors.New("run"), errors.New("check"), errors.New("upload")
	for _, tc := range []struct {
		name               string
		run, check, upload error
		want               error
		events             string
	}{
		{name: "success", events: "run,check,upload"},
		{name: "run failure stops", run: runErr, want: runErr, events: "run"},
		{name: "cancel stops", run: temporal.NewCanceledError("operator canceled"), events: "run"},
		{name: "check failure retains upload", check: checkErr, want: checkErr, events: "run,check,upload"},
		{name: "strict upload", upload: uploadErr, want: uploadErr, events: "run,check,upload"},
		{name: "check error wins", check: checkErr, upload: uploadErr, want: checkErr, events: "run,check,upload"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			var events []string
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				got, err := RunDiagnostic(ctx, func(workflow.Context) error { events = append(events, "run"); return tc.run }, func(workflow.Context) (string, error) {
					events = append(events, "check")
					return "opaque result", tc.check
				}, func(workflow.Context) error { events = append(events, "upload"); return tc.upload })
				want := tc.want
				if tc.name == "cancel stops" {
					want = tc.run
				}
				if !errors.Is(err, want) {
					t.Errorf("error=%v want %v", err, want)
				}
				if want == nil && got != "opaque result" {
					t.Errorf("result=%q", got)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(events, ","); got != tc.events {
				t.Errorf("events=%s want %s", got, tc.events)
			}
		})
	}
}

func TestRunDiagnosticStagesResetAndFinish(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                          string
		failed                        int
		fast                          bool
		resetErr, stageErr, finishErr error
		want                          string
	}{
		{name: "all", failed: -1, want: "reset,stage,reset,stage,finish"},
		{name: "early fast", failed: 0, fast: true, want: "reset,stage"},
		{name: "early slow", failed: 0, want: "reset,stage,reset,stage,finish"},
		{name: "last fast finishes", failed: 1, fast: true, want: "reset,stage,reset,stage,finish"},
		{name: "reset fails", failed: -1, resetErr: errors.New("reset"), want: "reset"},
		{name: "stage canceled", failed: -1, stageErr: temporal.NewCanceledError("canceled"), want: "reset,stage"},
		{name: "finish fails", failed: -1, finishErr: errors.New("finish"), want: "reset,stage,reset,stage,finish"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			var events []string
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				stages := make([]func(workflow.Context) (bool, error), 2)
				for i := range stages {
					i := i
					stages[i] = func(workflow.Context) (bool, error) {
						events = append(events, "stage")
						return i != tc.failed, tc.stageErr
					}
				}
				got, err := RunDiagnosticStages(ctx, stages, tc.fast, func(workflow.Context, int) error { events = append(events, "reset"); return tc.resetErr }, func(workflow.Context) error { events = append(events, "finish"); return tc.finishErr })
				wantErr := tc.resetErr
				if wantErr == nil {
					wantErr = tc.stageErr
				}
				if wantErr == nil {
					wantErr = tc.finishErr
				}
				if !errors.Is(err, wantErr) {
					t.Errorf("error=%v want %v", err, wantErr)
				}
				if err == nil && got != (tc.failed < 0) {
					t.Errorf("healthy=%v", got)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(events, ","); got != tc.want {
				t.Errorf("events=%s want %s", got, tc.want)
			}
		})
	}
}

type postCodeExecutor struct {
	*commandtest.MockCommandExecutor
	result *command.ExecuteCommandResult
	err    error
	calls  []command.ExecuteCommandArgs
}

func (e *postCodeExecutor) ExecuteCommand(_ workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	e.calls = append(e.calls, args)
	return e.result, e.err
}

func TestReadPostCodeOperatorInvocation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		result *command.ExecuteCommandResult
		err    error
		want   string
	}{
		{name: "normalized", result: &command.ExecuteCommandResult{Stdout: "  Ab \n"}},
		{name: "nil", want: "POST code query returned nil result"},
		{name: "exit", result: &command.ExecuteCommandResult{ExitCode: 9, Stderr: "full diagnostic detail"}, want: "POST code query failed with exit code 9: full diagnostic detail"},
		{name: "transport", err: errors.New("transport"), want: "failed to execute POST code query: transport"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			executor := &postCodeExecutor{result: tc.result, err: tc.err}
			invocation := command.ExecuteCommandArgs{NodeID: "control-1", Command: "operator-query", Args: []string{"--code"}, Environment: map[string]string{"TOKEN": "{secret:OPERATOR_TOKEN}"}}
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				got, err := ReadPostCode(ctx, executor, invocation)
				if tc.want != "" {
					if err == nil || err.Error() != tc.want {
						t.Errorf("error=%v want %s", err, tc.want)
					}
				} else if err != nil || got != "ab" {
					t.Errorf("result=%q error=%v", got, err)
				}
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(executor.calls, []command.ExecuteCommandArgs{invocation}) {
				t.Error("operator invocation changed")
			}
		})
	}
}
