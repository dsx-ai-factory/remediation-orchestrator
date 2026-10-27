// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

func TestUnlockGPUServices(t *testing.T) {
	testCases := []struct {
		name          string
		args          *unlockGPUServicesArgs
		mockResponses map[string]*command.ExecuteCommandResult
		mockErrors    map[string]error
		expectError   bool
		errorContains string
	}{
		{
			name: "successful service unlocking",
			args: &unlockGPUServicesArgs{
				nodeID:   "test-node",
				services: []string{"nvidia-persistenced", "nvidia-fabricmanager"},
			},
			mockResponses: map[string]*command.ExecuteCommandResult{
				"sudo systemctl unmask nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl enable nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl start nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl unmask nvidia-fabricmanager": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl enable nvidia-fabricmanager": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl start nvidia-fabricmanager": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
			},
			expectError: false,
		},
		{
			name: "unmask failure",
			args: &unlockGPUServicesArgs{
				nodeID:   "test-node",
				services: []string{"nvidia-persistenced"},
			},
			mockErrors: map[string]error{
				"sudo systemctl unmask nvidia-persistenced": fmt.Errorf("unmask failed"),
			},
			expectError:   true,
			errorContains: "failed to unmask service nvidia-persistenced on node test-node",
		},
		{
			name: "enable failure",
			args: &unlockGPUServicesArgs{
				nodeID:   "test-node",
				services: []string{"nvidia-persistenced"},
			},
			mockResponses: map[string]*command.ExecuteCommandResult{
				"sudo systemctl unmask nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
			},
			mockErrors: map[string]error{
				"sudo systemctl enable nvidia-persistenced": fmt.Errorf("enable failed"),
			},
			expectError:   true,
			errorContains: "failed to enable service nvidia-persistenced on node test-node",
		},
		{
			name: "start failure",
			args: &unlockGPUServicesArgs{
				nodeID:   "test-node",
				services: []string{"nvidia-persistenced"},
			},
			mockResponses: map[string]*command.ExecuteCommandResult{
				"sudo systemctl unmask nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl enable nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
			},
			mockErrors: map[string]error{
				"sudo systemctl start nvidia-persistenced": fmt.Errorf("start failed"),
			},
			expectError:   true,
			errorContains: "failed to start service nvidia-persistenced on node test-node",
		},
		{
			name: "multiple services with one failure",
			args: &unlockGPUServicesArgs{
				nodeID:   "test-node",
				services: []string{"nvidia-persistenced", "nvidia-fabricmanager"},
			},
			mockResponses: map[string]*command.ExecuteCommandResult{
				"sudo systemctl unmask nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl enable nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
				"sudo systemctl start nvidia-persistenced": {
					ExitCode: 0,
					Stdout:   "",
					Stderr:   "",
				},
			},
			mockErrors: map[string]error{
				"sudo systemctl unmask nvidia-fabricmanager": fmt.Errorf("unmask failed"),
			},
			expectError:   true,
			errorContains: "failed to unmask service nvidia-fabricmanager on node test-node",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			testSuite := &testsuite.WorkflowTestSuite{}
			env := testSuite.NewTestWorkflowEnvironment()

			// Create mock command module
			mockCmd := &mockCommandModule{
				executeCommandFunc: func(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
					cmd := args.Command
					if len(args.Args) > 0 {
						cmd = cmd + " " + joinArgs(args.Args)
					}
					if err, ok := tc.mockErrors[cmd]; ok {
						return nil, err
					}
					if result, ok := tc.mockResponses[cmd]; ok {
						return result, nil
					}
					return &command.ExecuteCommandResult{ExitCode: 0, Stdout: "", Stderr: ""}, nil
				},
			}

			// Use a real *Module and set its command field to the mock
			mod := &Module{
				command: mockCmd,
			}

			// Execute the workflow
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, err := unlockGPUServicesImpl(ctx, mod, tc.args)

				if tc.expectError {
					if err == nil {
						t.Errorf("Expected error but got nil")
						return err
					}
					if tc.errorContains != "" && !contains(err.Error(), tc.errorContains) {
						t.Errorf("Error message doesn't contain expected text. Got: %v, Expected to contain: %v",
							err.Error(), tc.errorContains)
					}
					return err
				}

				if err != nil {
					t.Errorf("Unexpected error: %v", err)
					return err
				}

				if result == nil {
					t.Error("Expected non-nil result")
					return nil
				}

				return nil
			})
		})
	}
}
