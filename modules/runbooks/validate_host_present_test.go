// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestValidateHostPresent(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}

	testCases := []struct {
		name                    string
		nodeIsReachable         bool
		testCommandIsSuccessful bool
	}{
		{
			name:                    "happy path",
			nodeIsReachable:         true,
			testCommandIsSuccessful: true,
		},
		{
			name:                    "node is offline",
			nodeIsReachable:         false,
			testCommandIsSuccessful: false,
		},
		{
			name:                    "node is online but command fails",
			nodeIsReachable:         true,
			testCommandIsSuccessful: false,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			// Test case setup
			env := ts.NewTestWorkflowEnvironment()
			cluster := CreateMockCluster(t, env)
			n := cluster.AddNode("node1234", "node-hostname")

			if testCase.nodeIsReachable {
				var echoResult basicCommandHandlerResult
				if testCase.testCommandIsSuccessful {
					echoResult = basicCommandHandlerResult{
						stdout: "test",
					}
				} else {
					echoResult = basicCommandHandlerResult{
						stderr:   "*crash*",
						exitCode: 1,
					}
				}
				n.AddBasicCommandHandler("echo test", echoResult)
			} else {
				n.SetOfflineForDuration(1000 * time.Hour)
			}

			mockModule := &Module{
				command:      cluster,
				nodeRegistry: cluster.BuildMockNodeRegistry(),
			}

			// Test case expectations
			workflowShouldSucceed := testCase.nodeIsReachable && testCase.testCommandIsSuccessful

			// Test case execution
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				_, err := validateHostPresentImpl(ctx, mockModule, &validateHostPresentArgs{
					nodeID: n.nodeID,
				})
				return err
			})

			// Test case assertions
			err := env.GetWorkflowError()
			if workflowShouldSucceed {
				if err != nil {
					t.Errorf("expected workflow to succeed, but it failed with %v", err)
				}
			} else {
				if err == nil {
					t.Errorf("expected workflow to fail, but it succeeded")
				}
			}
		})
	}
}
