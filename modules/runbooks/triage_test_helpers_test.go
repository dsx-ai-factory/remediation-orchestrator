// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
)

type parserTestCase[Input, Output any] struct {
	name    string
	input   Input
	want    Output
	wantErr bool
}

func runParserTests[Input, Output any](
	t *testing.T,
	tests []parserTestCase[Input, Output],
	parse func(Input) (Output, error),
) {
	t.Helper()
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, err := parse(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("parse() error = %v, wantErr %v", err, test.wantErr)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("parse() = %#v, want %#v", got, test.want)
			}
		})
	}
}

type errorParserTestCase struct {
	name    string
	input   string
	wantErr bool
}

func runErrorParserTests(
	t *testing.T,
	tests []errorParserTestCase,
	parse func(string) error,
) {
	t.Helper()
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := parse(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("parse() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}

func directTriageCommand(nodeID, name string, args ...string) command.ExecuteCommandArgs {
	return command.ExecuteCommandArgs{
		NodeID:  nodeID,
		Command: name,
		Args:    args,
		Timeout: 15 * time.Minute,
	}
}

func executeTriageWorkflow[Result any](
	t *testing.T,
	run func(workflow.Context) (*Result, error),
) (*Result, error) {
	t.Helper()
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	var result *Result
	var triageErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		result, triageErr = run(ctx)
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	return result, triageErr
}

func assertTriageError(
	t *testing.T,
	err error,
	want string,
	cause error,
) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Fatalf("triage error = %v, want %q", err, want)
	}
	if cause != nil && !errors.Is(err, cause) {
		t.Fatalf("triage error does not retain original cause: %v", err)
	}
}

func TestExecuteTriageSSH(t *testing.T) {
	t.Parallel()

	const nodeID = "node-1"
	args := directTriageCommand(nodeID, "synthetic-command", "--synthetic-argument")
	transportErr := errors.New("node.example: failed to run synthetic-command")
	tests := []struct {
		name     string
		response *commandtest.MockCommandResponse
		want     string
		cause    error
	}{
		{
			name:     "wraps transport errors",
			response: &commandtest.MockCommandResponse{Error: transportErr},
			want:     "inspect synthetic state: SSH command failed: node.example: failed to run synthetic-command",
			cause:    transportErr,
		},
		{
			name: "reports nonzero exits with command output",
			response: &commandtest.MockCommandResponse{Result: &command.ExecuteCommandResult{
				ExitCode: 7,
				Stdout:   "partial command output",
				Stderr:   "remote command diagnostic",
			}},
			want: "inspect synthetic state: command exited with code 7, stdout: partial command output, stderr: remote command diagnostic",
		},
		{
			name:     "rejects nil results",
			response: &commandtest.MockCommandResponse{},
			want:     "inspect synthetic state: command returned no result",
		},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			executor := commandtest.NewSequentialMockCommandExecutor(t,
				map[commandtest.MockExecuteCommandArgs][]*commandtest.MockCommandResponse{
					commandtest.NewMockExecuteCommandArgs(args): {test.response},
				},
			)
			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestWorkflowEnvironment()
			var result *command.ExecuteCommandResult
			var commandErr error
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, commandErr = executeTriageSSH(ctx, executor, "inspect synthetic state", args)
				return nil
			})
			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			if result != nil {
				t.Fatalf("executeTriageSSH() result = %#v, want nil", result)
			}
			assertTriageError(t, commandErr, test.want, test.cause)
		})
	}
}
