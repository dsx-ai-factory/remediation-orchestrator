// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs"
	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
)

func TestBashActivityRejectsInvalidCommandConfiguration(t *testing.T) {
	bridge := simcore.NewSSHBridge(simcore.SSHBridgeConfig{
		Handler: simcore.NewClusterCommandHandler(mcs.NewClusterState("node-1")),
		User:    "test-user", Password: "test-password", Logger: slogt.New(t),
	})
	host, err := bridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Stop)

	for _, tt := range []struct {
		name   string
		script string
		cause  string
	}{
		{
			name:   "heredoc delimiter in Slurm reason",
			script: "scontrol update reason=\"before\nINLINED_COMMAND_BODY\nprintf injected\n#\"",
			cause:  "command contains SSH heredoc delimiter",
		},
		{
			name:   "NUL in command",
			script: "printf 'sensitive\x00command'",
			cause:  "command contains NUL",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sa := &sshActivities{
				metrics: NewMetrics("test"),
				config: ModuleConfig{
					User: "test-user", ConnectTimeout: 5 * time.Second,
					ExecutionManagementDirectory: t.TempDir(),
					ClientOptions: map[string]*ClientOptions{
						clientOptionsNameDefault: {Password: "test-password", KnownHostsFile: knownHosts("")},
					},
				},
			}
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(temporallog.NewStructuredLogger(slogt.New(t)))
			env := suite.NewTestWorkflowEnvironment()
			env.RegisterActivity(sa.bashActivity)
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
					StartToCloseTimeout: time.Minute, HeartbeatTimeout: time.Minute,
					RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1},
				})
				return workflow.ExecuteActivity(ctx, sa.bashActivity, bashActivityArgs{Host: host, Script: tt.script}).Get(ctx, nil)
			})
			err := env.GetWorkflowError()
			var applicationError *temporal.ApplicationError
			if !errors.As(err, &applicationError) {
				t.Fatalf("Bash activity error = %v, want Temporal application error", err)
			}
			if applicationError.Type() != nonretryableErrorTypeSSHInvalidConfig || !applicationError.NonRetryable() {
				t.Fatalf("Bash activity error = %v, want nonretryable SSHInvalidConfigError", applicationError)
			}
			if cause := applicationError.Unwrap(); cause == nil || !strings.Contains(cause.Error(), tt.cause) {
				t.Errorf("error cause = %v, want %q", cause, tt.cause)
			}
			if strings.Contains(err.Error(), tt.script) {
				t.Error("invalid configuration error disclosed the command")
			}
		})
	}
}
