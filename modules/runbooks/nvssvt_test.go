// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"testing"

	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	report "github.com/dsx-ai-factory/remediation-orchestrator/sdk/testreport"
)

func TestNvssvtTest(t *testing.T) {
	tests := []struct {
		name           string
		args           *NvssvtTestArgs
		node           *noderegistry.DatacenterNode
		commandResults map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse
		wfrunExecErr   error
		resultsReport  *report.Report
		wantErr        error
	}{
		{
			name: "successful test execution",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags:  []string{"nvssvt"},
					NvssvtProfile: "test-profile",
					ScreenTestImage: &ImageConfig{
						Host: "test.registry",
						Org:  "test-org",
						Team: "test-team",
						Name: "test-image",
						Tag:  "latest",
					},
				},
				nodeID: "node1",
				test:   "test1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			commandResults: map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "/opt/screen_test/screen.py --debug nvssvt --test test1 --profile test-profile",
				}): {
					Result: &command.ExecuteCommandResult{
						ExitCode: 0,
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "feature flag disabled",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags: []string{},
				},
				nodeID: "node1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			wantErr: fmt.Errorf("NVSSVT is not enabled"),
		},
		{
			name: "nil config",
			args: &NvssvtTestArgs{
				config: nil,
				nodeID: "node1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			wantErr: fmt.Errorf("config is nil"),
		},
		{
			name: "nil screen test image",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags:    []string{"nvssvt"},
					NvssvtProfile:   "test-profile",
					ScreenTestImage: nil,
				},
				nodeID: "node1",
			},
			resultsReport: nil,
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			wantErr: fmt.Errorf("screen test image is required for NVSSVT tests but not configured"),
		},
		{
			name: "missing profile with no screen test image",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags:  []string{"nvssvt"},
					NvssvtProfile: "",
					// ScreenTestImage is nil by default
				},
				nodeID: "node1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			wantErr: fmt.Errorf("screen test image is required for NVSSVT tests but not configured"),
		},
		{
			name: "invalid image path",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags:    []string{"nvssvt"},
					NvssvtProfile:   "test-profile",
					ScreenTestImage: &ImageConfig{
						// Missing required fields
					},
				},
				nodeID: "node1",
				test:   "test1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			wantErr: fmt.Errorf("failed to get full image path: ImageConfig invalid: host is empty"),
		},
		{
			name: "with mellanox visible devices",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags:           []string{"nvssvt"},
					NvssvtProfile:          "test-profile",
					MellanoxVisibleDevices: "0,1",
					ScreenTestImage: &ImageConfig{
						Host: "test.registry",
						Org:  "test-org",
						Team: "test-team",
						Name: "test-image",
						Tag:  "latest",
					},
				},
				nodeID: "node1",
				test:   "test1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			commandResults: map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "/opt/screen_test/screen.py --debug nvssvt --test test1 --profile test-profile",
					Environment: map[string]string{
						"MELLANOX_VISIBLE_DEVICES": "0,1",
					},
				}): {
					Result: &command.ExecuteCommandResult{
						ExitCode: 0,
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "default profile when not specified",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags: []string{"nvssvt"},
					ScreenTestImage: &ImageConfig{
						Host: "test.registry",
						Org:  "test-org",
						Team: "test-team",
						Name: "test-image",
						Tag:  "latest",
					},
				},
				nodeID: "node1",
				test:   "test1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			commandResults: map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "/opt/screen_test/screen.py --debug nvssvt --test test1 --profile synthetic-profile",
				}): {
					Result: &command.ExecuteCommandResult{
						ExitCode: 0,
					},
				},
			},
			wantErr: nil,
		},
		{
			name: "no results report",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags:  []string{"nvssvt"},
					NvssvtProfile: "test-profile",
					ScreenTestImage: &ImageConfig{
						Host: "test.registry",
						Org:  "test-org",
						Team: "test-team",
						Name: "test-image",
						Tag:  "latest",
					},
				},
				nodeID: "node1",
				test:   "test1",
			},
			resultsReport: nil,
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			commandResults: map[commandtest.MockExecuteCommandArgs]*commandtest.MockCommandResponse{
				commandtest.NewMockExecuteCommandArgs(command.ExecuteCommandArgs{
					NodeID:  "node1",
					Command: "/opt/screen_test/screen.py --debug nvssvt --test test1 --profile test-profile",
				}): {
					Result: &command.ExecuteCommandResult{
						ExitCode: 0,
						// No results report
					},
				},
			},
			wantErr: fmt.Errorf("NVSSVT test failed - no results report"),
		},
		{
			name: "workflow execution timeout",
			args: &NvssvtTestArgs{
				config: &ClusterConfig{
					FeatureFlags:  []string{"nvssvt"},
					NvssvtProfile: "test-profile",
					ScreenTestImage: &ImageConfig{
						Host: "test.registry",
						Org:  "test-org",
						Team: "test-team",
						Name: "test-image",
						Tag:  "latest",
					},
				},
				nodeID: "node1",
				test:   "test1",
			},
			resultsReport: report.NewReport(report.Report{}),
			node: &noderegistry.DatacenterNode{
				ClusterID: "cluster1",
			},
			wfrunExecErr: fmt.Errorf("workflow execution timed out"),
			wantErr:      fmt.Errorf("failed to execute NVSSVT test test1 with profile test-profile: workflow execution timed out"),
		},
	}

	ts := &testsuite.WorkflowTestSuite{}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := ts.NewTestWorkflowEnvironment()
			env.OnGetVersion(nvssvtEnrootChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
			mockCmd := commandtest.NewMockCommandExecutor(tt.commandResults)

			m := &Module{
				nvssvtProfile: "synthetic-profile",
				command:       mockCmd,
				wfrunExecImpl: func(ctx workflow.Context, m *Module, args *wfrunExecArgs) (*wfrunExecResult, error) {
					if tt.wfrunExecErr != nil {
						return nil, tt.wfrunExecErr
					}
					return &wfrunExecResult{
						resultsReport: tt.resultsReport,
					}, nil
				},
			}

			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				_, err := nvssvtTest(ctx, m, tt.args)
				if err != nil && tt.wantErr == nil {
					t.Errorf("nvssvtTest() error = %v, wantErr %v", err, tt.wantErr)
				}
				if err == nil && tt.wantErr != nil {
					t.Errorf("nvssvtTest() error = %v, wantErr %v", err, tt.wantErr)
				}
				if err != nil && tt.wantErr != nil && err.Error() != tt.wantErr.Error() {
					t.Errorf("nvssvtTest() error = %v, wantErr %v", err, tt.wantErr)
				}
				return nil
			})
			if !env.IsWorkflowCompleted() {
				t.Fatal("legacy NVSSVT characterization workflow did not complete")
			}
			if err := env.GetWorkflowError(); err != nil {
				t.Fatalf("legacy NVSSVT characterization workflow failed: %v", err)
			}
		})
	}
}
