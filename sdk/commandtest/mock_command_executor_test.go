// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package commandtest

import (
	"errors"
	"fmt"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type mockContext struct {
	workflow.Context
}

// recordingTB keeps the failures a mock reports instead of failing the test.
type recordingTB struct {
	testing.TB
	errors []string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

func TestMockCommandExecutor(t *testing.T) {
	commandArgs := command.ExecuteCommandArgs{Command: "echo", Args: []string{"hello"}, NodeID: "node1"}
	recorder := &recordingTB{TB: t}
	mockExecutor := NewMockCommandExecutor(recorder, map[MockExecuteCommandArgs]*MockCommandResponse{
		NewMockExecuteCommandArgs(commandArgs):                                                   {Result: &command.ExecuteCommandResult{ExitCode: 0, Stdout: "hello\n"}},
		NewMockExecuteCommandArgs(command.ExecuteCommandArgs{Command: "error", NodeID: "node1"}): {Error: errors.New("simulated error")},
	})

	got, err := mockExecutor.ExecuteCommand(&mockContext{}, commandArgs)
	assertNoError(t, err)
	assertResult(t, &command.ExecuteCommandResult{ExitCode: 0, Stdout: "hello\n"}, got)
	mockExecutor.AssertExecuteCommandCalledWithArgs(t, commandArgs)

	got, err = mockExecutor.ExecuteCommand(&mockContext{}, command.ExecuteCommandArgs{Command: "unmocked", Args: []string{"a b"}, NodeID: "node1"})
	assertError(t, `commandtest: no mock for command "unmocked" with args ["a b"] on node "node1"`, err)
	if got != nil {
		t.Errorf("unmocked result = %#v, want nil", got)
	}
	assertEqual(t, 1, len(recorder.errors))

	_, err = mockExecutor.ExecuteCommand(&mockContext{}, command.ExecuteCommandArgs{Command: "error", NodeID: "node1"})
	assertError(t, "simulated error", err)
	assertEqual(t, 3, mockExecutor.GetExecuteCommandCallCount())
}

func TestCreateMockMapping(t *testing.T) {
	base := command.ExecuteCommandArgs{Command: "echo"}
	mapping := CreateMockMapping(base, map[string]MockResponse{
		"success": {ExitCode: 0, Stdout: "ok", Stderr: "warning"},
		"error":   {Err: errors.New("transport error")},
	})

	success := mapping[NewMockExecuteCommandArgs(command.ExecuteCommandArgs{NodeID: "success", Command: "echo"})]
	assertResult(t, &command.ExecuteCommandResult{ExitCode: 0, Stdout: "ok", Stderr: "warning"}, success.Result)
	errorResponse := mapping[NewMockExecuteCommandArgs(command.ExecuteCommandArgs{NodeID: "error", Command: "echo"})]
	assertError(t, "transport error", errorResponse.Error)
	assertEqual(t, MockResponse{ExitCode: 0, Stdout: "success"}, SuccessResponse())
	assertEqual(t, MockResponse{ExitCode: 7}, FailureResponse(7))
}

func TestMockCommandExecutorWaits(t *testing.T) {
	executor := NewMockCommandExecutor(t, map[MockExecuteCommandArgs]*MockCommandResponse{
		NewMockExecuteCommandArgs(command.ExecuteCommandArgs{NodeID: "reachable", Command: "echo", Args: []string{"test"}}):   {Result: &command.ExecuteCommandResult{ExitCode: 0}},
		NewMockExecuteCommandArgs(command.ExecuteCommandArgs{NodeID: "unreachable", Command: "echo", Args: []string{"test"}}): {Error: errors.New("unreachable")},
		NewMockExecuteCommandArgs(command.ExecuteCommandArgs{NodeID: "node1", Command: "test"}):                               {Result: &command.ExecuteCommandResult{ExitCode: 1}},
	})

	reachable, err := executor.WaitForResponse(&mockContext{}, command.WaitForResponseArgs{NodeID: "reachable"})
	assertNoError(t, err)
	assertEqual(t, true, reachable.Reachable)
	assertEqual(t, 1, reachable.Attempts)

	unreachable, err := executor.WaitForResponse(&mockContext{}, command.WaitForResponseArgs{NodeID: "unreachable"})
	assertNoError(t, err)
	assertEqual(t, false, unreachable.Reachable)
	assertEqual(t, "node not reachable", unreachable.LastError)

	notSuccessful, err := executor.WaitForSuccess(&mockContext{}, command.WaitForSuccessArgs{NodeID: "node1", Command: "test"})
	assertNoError(t, err)
	assertEqual(t, false, notSuccessful.Success)
	assertEqual(t, "command exited with code 1", notSuccessful.LastError)
	assertEqual(t, 3, executor.GetExecuteCommandCallCount())
}

func TestSequentialMockCommandExecutor(t *testing.T) {
	args := command.ExecuteCommandArgs{Command: "retry", Args: []string{"--attempt"}, NodeID: "node1"}
	executor := NewSequentialMockCommandExecutor(t, map[MockExecuteCommandArgs][]*MockCommandResponse{
		NewMockExecuteCommandArgs(args): {
			{Result: &command.ExecuteCommandResult{ExitCode: 1, Stderr: "first attempt failed"}},
			{Result: &command.ExecuteCommandResult{ExitCode: 1, Stderr: "second attempt failed"}},
			{Result: &command.ExecuteCommandResult{ExitCode: 0, Stdout: "success"}},
		},
	})

	for _, want := range []*command.ExecuteCommandResult{
		{ExitCode: 1, Stderr: "first attempt failed"},
		{ExitCode: 1, Stderr: "second attempt failed"},
		{ExitCode: 0, Stdout: "success"},
		{ExitCode: 0, Stdout: "success"},
	} {
		got, err := executor.ExecuteCommand(&mockContext{}, args)
		assertNoError(t, err)
		assertResult(t, want, got)
	}
	executor.AssertExecuteCommandCalledWithArgs(t, args)
	assertEqual(t, 4, executor.GetExecuteCommandCallCount())
}

func TestSequentialMockCommandExecutorWaits(t *testing.T) {
	probeArgs := command.ExecuteCommandArgs{NodeID: "node1", Command: "echo", Args: []string{"test"}}
	executor := NewSequentialMockCommandExecutor(t, map[MockExecuteCommandArgs][]*MockCommandResponse{
		NewMockExecuteCommandArgs(probeArgs): {
			{Error: errors.New("unreachable")},
			{Result: &command.ExecuteCommandResult{ExitCode: 0}},
		},
	})

	result, err := executor.WaitForResponse(&mockContext{}, command.WaitForResponseArgs{NodeID: "node1"})
	assertNoError(t, err)
	assertEqual(t, true, result.Reachable)
	assertEqual(t, 2, result.Attempts)
	assertEqual(t, 2, executor.GetExecuteCommandCallCount())
}

func TestSequentialMockCommandExecutorFailsUnmatchedCommands(t *testing.T) {
	recorder := &recordingTB{TB: t}
	executor := NewSequentialMockCommandExecutor(recorder, nil)

	got, err := executor.ExecuteCommand(&mockContext{}, command.ExecuteCommandArgs{Command: "unmocked", NodeID: "node1"})
	assertError(t, `commandtest: no mock for command "unmocked" with args [] on node "node1"`, err)
	if got != nil {
		t.Errorf("unmocked result = %#v, want nil", got)
	}

	probe, err := executor.WaitForResponse(&mockContext{}, command.WaitForResponseArgs{NodeID: "node1"})
	assertNoError(t, err)
	assertEqual(t, false, probe.Reachable)

	success, err := executor.WaitForSuccess(&mockContext{}, command.WaitForSuccessArgs{NodeID: "node1", Command: "check"})
	assertNoError(t, err)
	assertEqual(t, false, success.Success)
	assertEqual(t, 3, len(recorder.errors))
}

func TestMockExecuteCommandArgsKeepsArgListsApart(t *testing.T) {
	for _, tc := range []struct {
		name         string
		mapped, call command.ExecuteCommandArgs
	}{
		{name: "one arg with a space and two args", mapped: command.ExecuteCommandArgs{Command: "echo", Args: []string{"a b"}}, call: command.ExecuteCommandArgs{Command: "echo", Args: []string{"a", "b"}}},
		{name: "no args and one empty arg", mapped: command.ExecuteCommandArgs{Command: "echo"}, call: command.ExecuteCommandArgs{Command: "echo", Args: []string{""}}},
		{name: "dash in the node and in the command", mapped: command.ExecuteCommandArgs{NodeID: "a-b", Command: "c"}, call: command.ExecuteCommandArgs{NodeID: "a", Command: "b-c"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &recordingTB{TB: t}
			executor := NewMockCommandExecutor(recorder, map[MockExecuteCommandArgs]*MockCommandResponse{
				NewMockExecuteCommandArgs(tc.mapped): {Result: &command.ExecuteCommandResult{}},
			})
			if _, err := executor.ExecuteCommand(&mockContext{}, tc.call); err == nil {
				t.Errorf("ExecuteCommand(%#v) matched the mock for %#v", tc.call, tc.mapped)
			}
			assertEqual(t, 1, len(recorder.errors))
		})
	}
}

func TestSequentialMockCommandExecutorFailsEmptyResponses(t *testing.T) {
	args := command.ExecuteCommandArgs{Command: "retry", NodeID: "node1"}
	recorder := &recordingTB{TB: t}
	executor := NewSequentialMockCommandExecutor(recorder, map[MockExecuteCommandArgs][]*MockCommandResponse{
		NewMockExecuteCommandArgs(args): {},
	})

	got, err := executor.ExecuteCommand(&mockContext{}, args)
	assertError(t, `commandtest: no mock for command "retry" with args [] on node "node1"`, err)
	if got != nil {
		t.Errorf("empty responses result = %#v, want nil", got)
	}
	assertEqual(t, 1, len(recorder.errors))
}

func assertNoError(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func assertError(t testing.TB, want string, got error) {
	t.Helper()
	if got == nil {
		t.Fatalf("error: want %q, got nil", want)
	}
	assertEqual(t, want, got.Error())
}

func assertResult(t testing.TB, want, got *command.ExecuteCommandResult) {
	t.Helper()
	if got == nil {
		t.Fatalf("result: want %v, got nil", want)
	}
	assertEqual(t, want.ExitCode, got.ExitCode)
	assertEqual(t, want.Stdout, got.Stdout)
	assertEqual(t, want.Stderr, got.Stderr)
}

func assertEqual[T comparable](t testing.TB, want, got T) {
	t.Helper()
	if want != got {
		t.Errorf("want %v, got %v", want, got)
	}
}
