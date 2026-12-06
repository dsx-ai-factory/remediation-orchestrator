// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/shellquote"
)

// recordingHandler keeps each command the bridge hands it
type recordingHandler struct {
	mu       sync.Mutex
	commands []string
}

func (h *recordingHandler) HandleCommand(_, command string) *simcore.CommandResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.commands = append(h.commands, command)
	return &simcore.CommandResult{}
}

func TestBashActivityScriptReachesTheBridgeAsSent(t *testing.T) {
	handler := &recordingHandler{}
	bridge := simcore.NewSSHBridge(simcore.SSHBridgeConfig{
		Handler: handler,
		User:    "test-user", Password: "test-password", Logger: slogt.New(t),
	})
	host, err := bridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Stop)

	// bash keeps the value's leading spaces and blank line, and the script's
	// last newline, so the bridge must too
	script := shellquote.Join("set --", []string{"  indented\n\n  after a blank line"}) + "\nprintf '%s\\n' \"$1\"\n"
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
		return workflow.ExecuteActivity(ctx, sa.bashActivity, bashActivityArgs{Host: host, Script: script}).Get(ctx, nil)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	handler.mu.Lock()
	defer handler.mu.Unlock()
	if !slices.Contains(handler.commands, script) {
		t.Errorf("bridge handed the handler %q, want the script as sent %q", handler.commands, script)
	}
}
