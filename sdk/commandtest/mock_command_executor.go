// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package commandtest

import (
	"fmt"
	"reflect"
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// MockExecuteCommandArgs wraps command.ExecuteCommandArgs with a private key for mocking.
type MockExecuteCommandArgs struct {
	key string
}

// MockCommandResponse is the result or error returned for a mocked command execution.
type MockCommandResponse struct {
	Result *command.ExecuteCommandResult
	Error  error
}

// NewMockExecuteCommandArgs creates MockExecuteCommandArgs with a stable key. The
// node, command and each arg are quoted, so different calls never share a key.
func NewMockExecuteCommandArgs(args command.ExecuteCommandArgs) MockExecuteCommandArgs {
	key := fmt.Sprintf("%q %q %q", args.NodeID, args.Command, args.Args)

	return MockExecuteCommandArgs{key: key}
}

// MockResponse represents a simplified response for creating mock mappings.
type MockResponse struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Err      error
}

// CreateMockMapping creates a mock command executor mapping from simplified responses.
func CreateMockMapping(baseCmd command.ExecuteCommandArgs, responses map[string]MockResponse) map[MockExecuteCommandArgs]*MockCommandResponse {
	mapping := make(map[MockExecuteCommandArgs]*MockCommandResponse)

	for nodeID, response := range responses {
		cmdArgs := baseCmd
		cmdArgs.NodeID = nodeID

		mockArgs := NewMockExecuteCommandArgs(cmdArgs)
		if response.Err != nil {
			mapping[mockArgs] = &MockCommandResponse{Error: response.Err}
			continue
		}
		mapping[mockArgs] = &MockCommandResponse{Result: &command.ExecuteCommandResult{
			ExitCode: response.ExitCode,
			Stdout:   response.Stdout,
			Stderr:   response.Stderr,
		}}
	}

	return mapping
}

// SuccessResponse creates a successful mock response.
func SuccessResponse() MockResponse {
	return MockResponse{ExitCode: 0, Stdout: "success"}
}

// FailureResponse creates a failed mock response with the given exit code.
func FailureResponse(exitCode int) MockResponse {
	return MockResponse{ExitCode: exitCode}
}

// unmatched fails t for a command the mapping does not hold and returns the error
// the call gets. Errorf rather than Fatalf, since workflow code calls the mock off
// the test goroutine.
func unmatched(t testing.TB, args command.ExecuteCommandArgs) error {
	t.Helper()
	t.Errorf("commandtest: no mock for ExecuteCommand %#v", args)
	return fmt.Errorf("commandtest: no mock for command %q with args %q on node %q", args.Command, args.Args, args.NodeID)
}

// MockCommandExecutor implements command.CommandExecutor for tests.
type MockCommandExecutor struct {
	t              testing.TB
	commandMapping map[MockExecuteCommandArgs]*MockCommandResponse
	calledWithArgs []command.ExecuteCommandArgs
}

var _ command.CommandExecutor = (*MockCommandExecutor)(nil)

// NewMockCommandExecutor creates a mock command executor with the given results
// mapping. A command the mapping does not hold fails t and returns an error.
func NewMockCommandExecutor(t testing.TB, mapping map[MockExecuteCommandArgs]*MockCommandResponse) *MockCommandExecutor {
	return &MockCommandExecutor{
		t:              t,
		commandMapping: mapping,
		calledWithArgs: []command.ExecuteCommandArgs{},
	}
}

// ExecuteCommand looks up the result for args in the configured results map.
func (m *MockCommandExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	mock := NewMockExecuteCommandArgs(args)
	m.calledWithArgs = append(m.calledWithArgs, args)
	result, ok := m.commandMapping[mock]
	if !ok {
		return nil, unmatched(m.t, args)
	}
	if result.Error != nil {
		return nil, result.Error
	}
	return result.Result, nil
}

// WaitForResponse executes the configured response probe once.
func (m *MockCommandExecutor) WaitForResponse(ctx workflow.Context, args command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	result, err := m.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  args.NodeID,
		Command: "echo",
		Args:    []string{"test"},
	})
	if err == nil && result.ExitCode == 0 {
		return &command.WaitForResponseResult{Reachable: true, Attempts: 1}, nil
	}
	return &command.WaitForResponseResult{Reachable: false, Attempts: 1, LastError: "node not reachable"}, nil
}

// WaitForSuccess executes the configured command once.
func (m *MockCommandExecutor) WaitForSuccess(ctx workflow.Context, args command.WaitForSuccessArgs) (*command.WaitForSuccessResult, error) {
	result, err := m.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:   args.NodeID,
		Hostname: args.Hostname,
		IP:       args.IP,
		Command:  args.Command,
	})
	if err == nil && result.ExitCode == 0 {
		return &command.WaitForSuccessResult{Success: true, Attempts: 1, Result: result}, nil
	}

	lastError := "command did not succeed"
	if err != nil {
		lastError = err.Error()
	} else {
		lastError = fmt.Sprintf("command exited with code %d", result.ExitCode)
	}
	return &command.WaitForSuccessResult{Success: false, Attempts: 1, LastError: lastError}, nil
}

// AssertExecuteCommandCalledWithArgs fails t when ExecuteCommand was not called with args.
func (m *MockCommandExecutor) AssertExecuteCommandCalledWithArgs(t testing.TB, want command.ExecuteCommandArgs) {
	t.Helper()
	for _, got := range m.calledWithArgs {
		if reflect.DeepEqual(got, want) {
			return
		}
	}
	t.Fatalf("ExecuteCommand() args: want %v, got calls %v", want, m.calledWithArgs)
}

// GetExecuteCommandCallCount returns the number of times ExecuteCommand was called.
func (m *MockCommandExecutor) GetExecuteCommandCallCount() int {
	return len(m.calledWithArgs)
}

// SequentialMockCommandExecutor implements command.CommandExecutor with sequential responses.
type SequentialMockCommandExecutor struct {
	t              testing.TB
	commandMapping map[MockExecuteCommandArgs][]*MockCommandResponse
	responseIndex  map[string]int
	calledWithArgs []command.ExecuteCommandArgs
}

var _ command.CommandExecutor = (*SequentialMockCommandExecutor)(nil)

// NewSequentialMockCommandExecutor creates a sequential mock executor with the
// given mapping. A command the mapping does not hold fails t and returns an error.
func NewSequentialMockCommandExecutor(t testing.TB, mapping map[MockExecuteCommandArgs][]*MockCommandResponse) *SequentialMockCommandExecutor {
	return &SequentialMockCommandExecutor{
		t:              t,
		commandMapping: mapping,
		responseIndex:  make(map[string]int),
		calledWithArgs: []command.ExecuteCommandArgs{},
	}
}

// ExecuteCommand returns sequential responses for repeated calls with the same args.
func (m *SequentialMockCommandExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	mock := NewMockExecuteCommandArgs(args)
	m.calledWithArgs = append(m.calledWithArgs, args)

	responses := m.commandMapping[mock]
	if len(responses) == 0 {
		return nil, unmatched(m.t, args)
	}

	idx := m.responseIndex[mock.key]
	if idx >= len(responses) {
		lastResponse := responses[len(responses)-1]
		if lastResponse.Error != nil {
			return nil, lastResponse.Error
		}
		return lastResponse.Result, nil
	}

	response := responses[idx]
	m.responseIndex[mock.key] = idx + 1
	if response.Error != nil {
		return nil, response.Error
	}
	return response.Result, nil
}

// WaitForResponse iterates through configured probe responses until success or exhaustion.
func (m *SequentialMockCommandExecutor) WaitForResponse(ctx workflow.Context, args command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	mockKey := NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
		NodeID:  args.NodeID,
		Command: "echo",
		Args:    []string{"test"},
	})
	// an unmapped probe still runs once, so it fails like any unmapped command
	maxAttempts := max(len(m.commandMapping[mockKey]), 1)

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		result, err := m.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  args.NodeID,
			Command: "echo",
			Args:    []string{"test"},
		})
		if err == nil && result.ExitCode == 0 {
			return &command.WaitForResponseResult{Reachable: true, Attempts: attempt}, nil
		}
	}
	return &command.WaitForResponseResult{Reachable: false, Attempts: maxAttempts, LastError: "node not reachable"}, nil
}

// WaitForSuccess iterates through configured command responses until success or exhaustion.
func (m *SequentialMockCommandExecutor) WaitForSuccess(ctx workflow.Context, args command.WaitForSuccessArgs) (*command.WaitForSuccessResult, error) {
	mockKey := NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
		NodeID:   args.NodeID,
		Hostname: args.Hostname,
		IP:       args.IP,
		Command:  args.Command,
	})
	// an unmapped command still runs once, so it fails like any other
	maxAttempts := max(len(m.commandMapping[mockKey]), 1)

	var lastError string
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		result, err := m.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:   args.NodeID,
			Hostname: args.Hostname,
			IP:       args.IP,
			Command:  args.Command,
		})
		if err == nil && result.ExitCode == 0 {
			return &command.WaitForSuccessResult{Success: true, Attempts: attempt, Result: result}, nil
		}
		if err != nil {
			lastError = err.Error()
		} else {
			lastError = fmt.Sprintf("command exited with code %d", result.ExitCode)
		}
	}
	return &command.WaitForSuccessResult{Success: false, Attempts: maxAttempts, LastError: lastError}, nil
}

// AssertExecuteCommandCalledWithArgs fails t when ExecuteCommand was not called with args.
func (m *SequentialMockCommandExecutor) AssertExecuteCommandCalledWithArgs(t testing.TB, want command.ExecuteCommandArgs) {
	t.Helper()
	for _, got := range m.calledWithArgs {
		if reflect.DeepEqual(got, want) {
			return
		}
	}
	t.Fatalf("ExecuteCommand() args: want %v, got calls %v", want, m.calledWithArgs)
}

// GetExecuteCommandCallCount returns the number of times ExecuteCommand was called.
func (m *SequentialMockCommandExecutor) GetExecuteCommandCallCount() int {
	return len(m.calledWithArgs)
}
