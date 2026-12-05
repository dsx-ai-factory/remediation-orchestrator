// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
)

func TestPollReboot(t *testing.T) {
	config := &ClusterConfig{
		ClusterID: "test-cluster",
	}

	tests := []struct {
		name                string
		args                PollRebootArgs
		commandMocks        map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse
		wantReachable       bool
		wantRebootConfirmed bool
		wantErr             bool
	}{
		{
			name: "successful reboot - node responds and uptime is low",
			args: PollRebootArgs{
				config:         config,
				NodeID:         "node1",
				ClusterID:      "cluster1",
				rebootIssuedAt: time.Now().Add(-1 * time.Hour),
			},
			commandMocks: map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "echo",
					Args:    []string{"test"},
				}): {Result: &command.ExecuteCommandResult{ExitCode: 0, Stdout: "test"}},
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "cat",
					Args:    []string{"/proc/uptime"},
				}): {Result: &command.ExecuteCommandResult{ExitCode: 0, Stdout: "5.00 4.50\n"}},
			},
			wantReachable:       true,
			wantRebootConfirmed: true,
			wantErr:             false,
		},
		{
			name: "node not responding - command fails",
			args: PollRebootArgs{
				config:         config,
				NodeID:         "node1",
				ClusterID:      "cluster1",
				rebootIssuedAt: time.Now().Add(-1 * time.Hour),
			},
			commandMocks: map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "echo",
					Args:    []string{"test"},
				}): {Result: &command.ExecuteCommandResult{ExitCode: 1, Stderr: "connection refused"}},
			},
			wantReachable:       false,
			wantRebootConfirmed: false,
			wantErr:             false,
		},
		{
			name: "reboot not confirmed - uptime predates reboot command",
			args: PollRebootArgs{
				config:         config,
				NodeID:         "node1",
				ClusterID:      "cluster1",
				rebootIssuedAt: time.Now(),
			},
			commandMocks: map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "echo",
					Args:    []string{"test"},
				}): {Result: &command.ExecuteCommandResult{ExitCode: 0, Stdout: "test"}},
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "cat",
					Args:    []string{"/proc/uptime"},
				}): {Result: &command.ExecuteCommandResult{ExitCode: 0, Stdout: "9999.00 9990.00\n"}},
			},
			wantReachable:       true,
			wantRebootConfirmed: false,
			wantErr:             false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var ts testsuite.WorkflowTestSuite
			env := ts.NewTestWorkflowEnvironment()

			m := &Module{
				command: commandtest.NewMockCommandExecutor(t, tt.commandMocks),
			}

			var reachable, rebootConfirmed bool
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				result, err := pollReboot(ctx, m, &tt.args)
				if err != nil {
					return err
				}
				reachable = result.Reachable
				rebootConfirmed = result.RebootConfirmed
				return nil
			})

			if !env.IsWorkflowCompleted() {
				t.Error("workflow did not complete")
			}

			workflowErr := env.GetWorkflowError()
			if (workflowErr != nil) != tt.wantErr {
				t.Errorf("pollReboot() error = %v, wantErr %v", workflowErr, tt.wantErr)
			}

			if !tt.wantErr {
				if reachable != tt.wantReachable {
					t.Errorf("pollReboot() Reachable = %v, want %v", reachable, tt.wantReachable)
				}
				if rebootConfirmed != tt.wantRebootConfirmed {
					t.Errorf("pollReboot() RebootConfirmed = %v, want %v", rebootConfirmed, tt.wantRebootConfirmed)
				}
			}
		})
	}
}
