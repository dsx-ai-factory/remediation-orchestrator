// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package command

import (
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
)

func TestShellQuote(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{
			name:  "plain",
			value: "artifact_tool",
			want:  "'artifact_tool'",
		},
		{
			name:  "spaces",
			value: "/tmp/artifact tool",
			want:  "'/tmp/artifact tool'",
		},
		{
			name:  "single quote",
			value: "/tmp/artifact_tool/a'b",
			want:  `'/tmp/artifact_tool/a'\''b'`,
		},
		{
			name:  "command substitution",
			value: "/tmp/artifact_tool/$(whoami)",
			want:  "'/tmp/artifact_tool/$(whoami)'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ShellQuote(tt.value); got != tt.want {
				t.Fatalf("ShellQuote(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

func TestModuleConfig_Validate(t *testing.T) {
	testCases := []struct {
		name    string
		config  ModuleConfig
		wantErr bool
	}{
		{
			name: "valid config",
			config: ModuleConfig{
				DefaultTimeout:  "2m",
				ExecutionMethod: "ssh",
			},
			wantErr: false,
		},
		{
			name: "zero timeout is invalid",
			config: ModuleConfig{
				DefaultTimeout:  "0m",
				ExecutionMethod: "ssh",
			},
			wantErr: true,
		},
		{
			name: "negative timeout is invalid",
			config: ModuleConfig{
				DefaultTimeout:  "-1m",
				ExecutionMethod: "ssh",
			},
			wantErr: true,
		},
		{
			name: "invalid execution method",
			config: ModuleConfig{
				DefaultTimeout:  "2m",
				ExecutionMethod: "invalid",
			},
			wantErr: true,
		},
		{
			name: "missing execution method",
			config: ModuleConfig{
				DefaultTimeout:  "2m",
				ExecutionMethod: "",
			},
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.config.Validate()
			if (err != nil) != tc.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewModule(t *testing.T) {
	// Test with nil config
	t.Run("nil config", func(t *testing.T) {
		executors := map[string]CommandExecutor{}
		mod, err := NewModule(nil, executors, featureflags.NewMockFeatureFlags(nil))
		if err == nil {
			t.Errorf("NewModule() error = nil, expected error when config is nil")
			return
		}
		if mod != nil {
			t.Errorf("NewModule() unexpectedly returned a non-nil module")
			return
		}
	})

	// Test with custom config
	t.Run("custom config", func(t *testing.T) {
		executors := map[string]CommandExecutor{
			"ssh": &mockExecutor{},
		}
		config := &ModuleConfig{
			DefaultTimeout:  "30m",
			ExecutionMethod: "ssh",
		}
		mod, err := NewModule(config, executors, featureflags.NewMockFeatureFlags(nil))
		if err != nil {
			t.Errorf("NewModule() error = %v, wantErr false", err)
			return
		}
		if mod == nil {
			t.Errorf("NewModule() returned nil module")
			return
		}
		if mod.config.DefaultTimeout != "30m" {
			t.Errorf("NewModule() should use provided config, expected timeout 30m, got %s", mod.config.DefaultTimeout)
		}
	})

	// Test with missing executor
	t.Run("missing executor", func(t *testing.T) {
		executors := map[string]CommandExecutor{
			"other": &mockExecutor{}, // Different executor than what's in config
		}
		config := &ModuleConfig{
			DefaultTimeout:  "30m",
			ExecutionMethod: "ssh",
		}
		mod, err := NewModule(config, executors, featureflags.NewMockFeatureFlags(nil))
		if err == nil {
			t.Errorf("NewModule() error = nil, expected error when executor not found")
			return
		}
		if mod != nil {
			t.Errorf("NewModule() unexpectedly returned a non-nil module")
			return
		}
	})
}

// mockExecutor is a mock implementation of CommandExecutor
type mockExecutor struct {
	executeCommandFunc  func(ctx workflow.Context, args ExecuteCommandArgs) (*ExecuteCommandResult, error)
	waitForResponseFunc func(ctx workflow.Context, args WaitForResponseArgs) (*WaitForResponseResult, error)
	waitForSuccessFunc  func(ctx workflow.Context, args WaitForSuccessArgs) (*WaitForSuccessResult, error)
}

// ExecuteCommand implements the CommandExecutor interface
func (m *mockExecutor) ExecuteCommand(ctx workflow.Context, args ExecuteCommandArgs) (*ExecuteCommandResult, error) {
	if m.executeCommandFunc != nil {
		return m.executeCommandFunc(ctx, args)
	}
	return &ExecuteCommandResult{ExitCode: 0, Stdout: "mock output", Stderr: ""}, nil
}

// WaitForResponse implements the CommandExecutor interface
func (m *mockExecutor) WaitForResponse(ctx workflow.Context, args WaitForResponseArgs) (*WaitForResponseResult, error) {
	if m.waitForResponseFunc != nil {
		return m.waitForResponseFunc(ctx, args)
	}
	return &WaitForResponseResult{Reachable: true, Attempts: 1}, nil
}

func (m *mockExecutor) WaitForSuccess(ctx workflow.Context, args WaitForSuccessArgs) (*WaitForSuccessResult, error) {
	if m.waitForSuccessFunc != nil {
		return m.waitForSuccessFunc(ctx, args)
	}
	return &WaitForSuccessResult{
		Success:  true,
		Attempts: 1,
		Result:   &ExecuteCommandResult{ExitCode: 0},
	}, nil
}

func TestExecuteCommand(t *testing.T) {
	testCases := []struct {
		name            string
		executionMethod string
		args            ExecuteCommandArgs
		mockResult      *ExecuteCommandResult
		mockError       error
		expectError     bool
		errorContains   string
	}{
		{
			name:            "successful execution",
			executionMethod: "ssh",
			args: ExecuteCommandArgs{
				Command: "echo",
				Args:    []string{"hello"},
				Timeout: 5 * time.Minute,
				NodeID:  "123",
			},
			mockResult: &ExecuteCommandResult{
				ExitCode: 0,
				Stdout:   "hello",
				Stderr:   "",
			},
			mockError:   nil,
			expectError: false,
		},
		{
			name:            "successful execution with hostname instead of node ID",
			executionMethod: "ssh",
			args: ExecuteCommandArgs{
				Command:  "echo",
				Args:     []string{"hello"},
				Timeout:  5 * time.Minute,
				Hostname: "worker-1",
			},
			mockResult: &ExecuteCommandResult{
				ExitCode: 0,
				Stdout:   "hello",
				Stderr:   "",
			},
			mockError:   nil,
			expectError: false,
		},
		{
			name:            "successful execution with IP instead of node ID",
			executionMethod: "ssh",
			args: ExecuteCommandArgs{
				Command: "echo",
				Args:    []string{"hello"},
				Timeout: 5 * time.Minute,
				IP:      netip.MustParseAddr("10.0.0.50"),
			},
			mockResult: &ExecuteCommandResult{
				ExitCode: 0,
				Stdout:   "hello",
				Stderr:   "",
			},
			mockError:   nil,
			expectError: false,
		},
		{
			name:            "successful execution without a user timeout",
			executionMethod: "ssh",
			args: ExecuteCommandArgs{
				Command:            "echo",
				Args:               []string{"hello"},
				DisableUserTimeout: true,
				NodeID:             "123",
			},
			mockResult: &ExecuteCommandResult{
				ExitCode: 0,
				Stdout:   "hello",
			},
		},
		{
			name:            "execution error",
			executionMethod: "ssh",
			args: ExecuteCommandArgs{
				Command: "bad-command",
				Args:    []string{},
				Timeout: 1 * time.Minute,
				NodeID:  "123",
			},
			mockResult:  nil,
			mockError:   fmt.Errorf("command execution failed"),
			expectError: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Create a mock executor
			mockExec := &mockExecutor{
				executeCommandFunc: func(ctx workflow.Context, args ExecuteCommandArgs) (*ExecuteCommandResult, error) {
					if args.Command != tc.args.Command {
						t.Errorf("Expected command %s, got %s", tc.args.Command, args.Command)
					}
					if !reflect.DeepEqual(args.Args, tc.args.Args) {
						t.Errorf("Expected args %v, got %v", tc.args.Args, args.Args)
					}
					if args.Timeout != tc.args.Timeout {
						t.Errorf("Expected timeout %v, got %v", tc.args.Timeout, args.Timeout)
					}
					if args.DisableUserTimeout != tc.args.DisableUserTimeout {
						t.Errorf("Expected DisableUserTimeout %t, got %t", tc.args.DisableUserTimeout, args.DisableUserTimeout)
					}
					if args.NodeID != tc.args.NodeID {
						t.Errorf("Expected nodeID %s, got %s", tc.args.NodeID, args.NodeID)
					}
					if args.Hostname != tc.args.Hostname {
						t.Errorf("Expected hostname %s, got %s", tc.args.Hostname, args.Hostname)
					}
					if args.IP != tc.args.IP {
						t.Errorf("Expected IP %s, got %s", tc.args.IP, args.IP)
					}

					return tc.mockResult, tc.mockError
				},
			}

			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestWorkflowEnvironment()

			executors := map[string]CommandExecutor{
				"ssh": mockExec,
			}

			config := &ModuleConfig{
				DefaultTimeout:  "2m",
				ExecutionMethod: tc.executionMethod,
			}

			module, err := NewModule(config, executors, featureflags.NewMockFeatureFlags(map[string]bool{}))
			if err != nil {
				t.Fatalf("Failed to create module: %v", err)
			}

			// Execute the command
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, err := module.ExecuteCommand(ctx, tc.args)

				// Check if we expect an error
				if tc.expectError {
					if err == nil {
						t.Errorf("Expected error but got nil")
						return err
					}

					if tc.errorContains != "" && !strings.Contains(err.Error(), tc.errorContains) {
						t.Errorf("Error message doesn't contain expected text. Got: %v, Expected to contain: %v",
							err.Error(), tc.errorContains)
					}
					return err
				}

				// If we don't expect an error, but got one
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
					return err
				}

				// Check the result
				if result.ExitCode != tc.mockResult.ExitCode {
					t.Errorf("Expected exit code %d, got %d", tc.mockResult.ExitCode, result.ExitCode)
				}
				if result.Stdout != tc.mockResult.Stdout {
					t.Errorf("Expected stdout %q, got %q", tc.mockResult.Stdout, result.Stdout)
				}
				if result.Stderr != tc.mockResult.Stderr {
					t.Errorf("Expected stderr %q, got %q", tc.mockResult.Stderr, result.Stderr)
				}
				return nil
			})
		})
	}
}

func TestWaitForResponse(t *testing.T) {
	testCases := []struct {
		name          string
		args          WaitForResponseArgs
		mockResult    *WaitForResponseResult
		mockError     error
		expectError   bool
		errorContains string
		validateArgs  func(t *testing.T, args WaitForResponseArgs)
	}{
		{
			name: "wait with node ID",
			args: WaitForResponseArgs{
				NodeID:       "node-123",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForResponseResult{Reachable: true, Attempts: 1},
			validateArgs: func(t *testing.T, args WaitForResponseArgs) {
				if args.NodeID != "node-123" {
					t.Errorf("Expected NodeID %q, got %q", "node-123", args.NodeID)
				}
			},
		},
		{
			name: "wait with hostname instead of node ID",
			args: WaitForResponseArgs{
				Hostname:     "worker-1",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForResponseResult{Reachable: true, Attempts: 2},
			validateArgs: func(t *testing.T, args WaitForResponseArgs) {
				if args.NodeID != "" {
					t.Errorf("Expected empty NodeID, got %q", args.NodeID)
				}
				if args.Hostname != "worker-1" {
					t.Errorf("Expected Hostname %q, got %q", "worker-1", args.Hostname)
				}
			},
		},
		{
			name: "wait with IP instead of node ID",
			args: WaitForResponseArgs{
				IP:           netip.MustParseAddr("10.0.0.50"),
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForResponseResult{Reachable: true, Attempts: 1},
			validateArgs: func(t *testing.T, args WaitForResponseArgs) {
				if args.NodeID != "" {
					t.Errorf("Expected empty NodeID, got %q", args.NodeID)
				}
				if args.IP != netip.MustParseAddr("10.0.0.50") {
					t.Errorf("Expected IP 10.0.0.50, got %s", args.IP)
				}
			},
		},
		{
			name: "wait with hostname and node ID both set",
			args: WaitForResponseArgs{
				NodeID:       "node-123",
				Hostname:     "worker-1",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForResponseResult{Reachable: true, Attempts: 1},
			validateArgs: func(t *testing.T, args WaitForResponseArgs) {
				if args.NodeID != "node-123" {
					t.Errorf("Expected NodeID %q, got %q", "node-123", args.NodeID)
				}
				if args.Hostname != "worker-1" {
					t.Errorf("Expected Hostname %q, got %q", "worker-1", args.Hostname)
				}
			},
		},
		{
			name: "wait returns unreachable",
			args: WaitForResponseArgs{
				Hostname:     "dead-host",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForResponseResult{Reachable: false, Attempts: 10, LastError: "connection refused"},
		},
		{
			name: "wait with executor error",
			args: WaitForResponseArgs{
				NodeID:       "node-123",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockError:     fmt.Errorf("executor failed"),
			expectError:   true,
			errorContains: "executor failed",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockExec := &mockExecutor{
				waitForResponseFunc: func(ctx workflow.Context, args WaitForResponseArgs) (*WaitForResponseResult, error) {
					if tc.validateArgs != nil {
						tc.validateArgs(t, args)
					}
					if tc.mockError != nil {
						return nil, tc.mockError
					}
					return tc.mockResult, nil
				},
			}

			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestWorkflowEnvironment()

			executors := map[string]CommandExecutor{
				"ssh": mockExec,
			}

			config := &ModuleConfig{
				DefaultTimeout:  "2m",
				ExecutionMethod: "ssh",
			}

			module, err := NewModule(config, executors, featureflags.NewMockFeatureFlags(map[string]bool{}))
			if err != nil {
				t.Fatalf("Failed to create module: %v", err)
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, err := module.WaitForResponse(ctx, tc.args)

				if tc.expectError {
					if err == nil {
						t.Errorf("Expected error but got nil")
						return nil
					}
					if tc.errorContains != "" && !strings.Contains(err.Error(), tc.errorContains) {
						t.Errorf("Error message doesn't contain %q. Got: %v", tc.errorContains, err.Error())
					}
					return nil
				}

				if err != nil {
					t.Errorf("Unexpected error: %v", err)
					return nil
				}

				if result.Reachable != tc.mockResult.Reachable {
					t.Errorf("Expected Reachable=%v, got %v", tc.mockResult.Reachable, result.Reachable)
				}
				if result.Attempts != tc.mockResult.Attempts {
					t.Errorf("Expected Attempts=%d, got %d", tc.mockResult.Attempts, result.Attempts)
				}
				if result.LastError != tc.mockResult.LastError {
					t.Errorf("Expected LastError=%q, got %q", tc.mockResult.LastError, result.LastError)
				}
				return nil
			})
		})
	}
}

func TestWaitForSuccess(t *testing.T) {
	testCases := []struct {
		name          string
		args          WaitForSuccessArgs
		mockResult    *WaitForSuccessResult
		mockError     error
		expectError   bool
		errorContains string
		validateArgs  func(t *testing.T, args WaitForSuccessArgs)
	}{
		{
			name: "wait with node ID",
			args: WaitForSuccessArgs{
				NodeID:       "node-123",
				Command:      "test -f /tmp/ready",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForSuccessResult{
				Success:  true,
				Attempts: 1,
				Result:   &ExecuteCommandResult{ExitCode: 0},
			},
			validateArgs: func(t *testing.T, args WaitForSuccessArgs) {
				if args.NodeID != "node-123" {
					t.Errorf("Expected NodeID %q, got %q", "node-123", args.NodeID)
				}
				if args.Command != "test -f /tmp/ready" {
					t.Errorf("Expected command %q, got %q", "test -f /tmp/ready", args.Command)
				}
			},
		},
		{
			name: "wait with hostname instead of node ID",
			args: WaitForSuccessArgs{
				Hostname:     "worker-1",
				Command:      "systemctl is-active foo",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForSuccessResult{
				Success:  true,
				Attempts: 2,
				Result:   &ExecuteCommandResult{ExitCode: 0, Stdout: "active\n"},
			},
			validateArgs: func(t *testing.T, args WaitForSuccessArgs) {
				if args.NodeID != "" {
					t.Errorf("Expected empty NodeID, got %q", args.NodeID)
				}
				if args.Hostname != "worker-1" {
					t.Errorf("Expected Hostname %q, got %q", "worker-1", args.Hostname)
				}
			},
		},
		{
			name: "wait with IP instead of node ID",
			args: WaitForSuccessArgs{
				IP:           netip.MustParseAddr("10.0.0.50"),
				Command:      "test -f /tmp/ready",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockResult: &WaitForSuccessResult{
				Success:  true,
				Attempts: 1,
				Result:   &ExecuteCommandResult{ExitCode: 0},
			},
			validateArgs: func(t *testing.T, args WaitForSuccessArgs) {
				if args.NodeID != "" {
					t.Errorf("Expected empty NodeID, got %q", args.NodeID)
				}
				if args.IP != netip.MustParseAddr("10.0.0.50") {
					t.Errorf("Expected IP 10.0.0.50, got %s", args.IP)
				}
			},
		},
		{
			name: "wait returns unsuccessful",
			args: WaitForSuccessArgs{
				NodeID:       "node-123",
				Command:      "test -f /tmp/ready",
				PollInterval: time.Second,
				MaxDuration:  5 * time.Second,
			},
			mockResult: &WaitForSuccessResult{Success: false, Attempts: 10, LastError: "command exited with code 1"},
		},
		{
			name: "wait with executor error",
			args: WaitForSuccessArgs{
				NodeID:       "node-123",
				Command:      "test -f /tmp/ready",
				PollInterval: 30 * time.Second,
				MaxDuration:  5 * time.Minute,
			},
			mockError:     fmt.Errorf("executor failed"),
			expectError:   true,
			errorContains: "executor failed",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockExec := &mockExecutor{
				waitForSuccessFunc: func(ctx workflow.Context, args WaitForSuccessArgs) (*WaitForSuccessResult, error) {
					if tc.validateArgs != nil {
						tc.validateArgs(t, args)
					}
					if tc.mockError != nil {
						return nil, tc.mockError
					}
					return tc.mockResult, nil
				},
			}

			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestWorkflowEnvironment()

			executors := map[string]CommandExecutor{
				"ssh": mockExec,
			}
			config := &ModuleConfig{
				DefaultTimeout:  "2m",
				ExecutionMethod: "ssh",
			}

			module, err := NewModule(config, executors, featureflags.NewMockFeatureFlags(map[string]bool{}))
			if err != nil {
				t.Fatalf("Failed to create module: %v", err)
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, err := module.WaitForSuccess(ctx, tc.args)
				if tc.expectError {
					if err == nil {
						t.Errorf("Expected error but got nil")
						return nil
					}
					if tc.errorContains != "" && !strings.Contains(err.Error(), tc.errorContains) {
						t.Errorf("Error message doesn't contain %q. Got: %v", tc.errorContains, err.Error())
					}
					return nil
				}
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
					return nil
				}
				if result.Success != tc.mockResult.Success {
					t.Errorf("Expected Success=%v, got %v", tc.mockResult.Success, result.Success)
				}
				if result.Attempts != tc.mockResult.Attempts {
					t.Errorf("Expected Attempts=%d, got %d", tc.mockResult.Attempts, result.Attempts)
				}
				if result.LastError != tc.mockResult.LastError {
					t.Errorf("Expected LastError=%q, got %q", tc.mockResult.LastError, result.LastError)
				}
				if !reflect.DeepEqual(result.Result, tc.mockResult.Result) {
					t.Errorf("Expected Result=%v, got %v", tc.mockResult.Result, result.Result)
				}
				return nil
			})
		})
	}
}

func TestExecuteCommandWithHostnameAndIP(t *testing.T) {
	testCases := []struct {
		name             string
		args             ExecuteCommandArgs
		expectedHostname string
		expectedIP       netip.Addr
		expectedNodeID   string
	}{
		{
			name: "node ID only",
			args: ExecuteCommandArgs{
				Command: "echo",
				Args:    []string{"test"},
				Timeout: 1 * time.Minute,
				NodeID:  "node-123",
			},
			expectedNodeID: "node-123",
		},
		{
			name: "hostname only",
			args: ExecuteCommandArgs{
				Command:  "echo",
				Args:     []string{"test"},
				Timeout:  1 * time.Minute,
				Hostname: "worker-1",
			},
			expectedHostname: "worker-1",
		},
		{
			name: "IP only",
			args: ExecuteCommandArgs{
				Command: "echo",
				Args:    []string{"test"},
				Timeout: 1 * time.Minute,
				IP:      netip.MustParseAddr("192.168.1.100"),
			},
			expectedIP: netip.MustParseAddr("192.168.1.100"),
		},
		{
			name: "node ID with hostname fallback",
			args: ExecuteCommandArgs{
				Command:  "echo",
				Args:     []string{"test"},
				Timeout:  1 * time.Minute,
				NodeID:   "node-123",
				Hostname: "worker-1",
			},
			expectedNodeID:   "node-123",
			expectedHostname: "worker-1",
		},
		{
			name: "all three addressing methods",
			args: ExecuteCommandArgs{
				Command:  "echo",
				Args:     []string{"test"},
				Timeout:  1 * time.Minute,
				NodeID:   "node-123",
				Hostname: "worker-1",
				IP:       netip.MustParseAddr("10.0.0.50"),
			},
			expectedNodeID:   "node-123",
			expectedHostname: "worker-1",
			expectedIP:       netip.MustParseAddr("10.0.0.50"),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockExec := &mockExecutor{
				executeCommandFunc: func(ctx workflow.Context, args ExecuteCommandArgs) (*ExecuteCommandResult, error) {
					if args.NodeID != tc.expectedNodeID {
						t.Errorf("Expected NodeID %q, got %q", tc.expectedNodeID, args.NodeID)
					}
					if args.Hostname != tc.expectedHostname {
						t.Errorf("Expected Hostname %q, got %q", tc.expectedHostname, args.Hostname)
					}
					if args.IP != tc.expectedIP {
						t.Errorf("Expected IP %s, got %s", tc.expectedIP, args.IP)
					}
					return &ExecuteCommandResult{ExitCode: 0, Stdout: "ok", Stderr: ""}, nil
				},
			}

			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestWorkflowEnvironment()

			executors := map[string]CommandExecutor{"ssh": mockExec}
			config := &ModuleConfig{DefaultTimeout: "2m", ExecutionMethod: "ssh"}
			module, err := NewModule(config, executors, featureflags.NewMockFeatureFlags(map[string]bool{}))
			if err != nil {
				t.Fatalf("Failed to create module: %v", err)
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, err := module.ExecuteCommand(ctx, tc.args)
				if err != nil {
					t.Errorf("Unexpected error: %v", err)
					return nil
				}
				if result.ExitCode != 0 {
					t.Errorf("Expected exit code 0, got %d", result.ExitCode)
				}
				return nil
			})
		})
	}
}
