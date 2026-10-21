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
	"context"
	"reflect"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sshexec"
)

func TestNewBashActivityResultIncludesNodeLocalArtifacts(t *testing.T) {
	t.Parallel()

	got := newBashActivityResult(&sshexec.Result{
		ExitCode: 17,
		Stdout:   "synthetic stdout",
		Stderr:   "synthetic stderr",
	}, "/var/lib/maestro/ssh/fake-run/fake-command")
	want := &bashActivityResult{
		ExitCode: 17,
		Stdout:   "synthetic stdout",
		Stderr:   "synthetic stderr",
		Artifacts: &command.ExecuteCommandArtifacts{
			ExecutionDirectory: "/var/lib/maestro/ssh/fake-run/fake-command",
			StdoutPath:         "/var/lib/maestro/ssh/fake-run/fake-command/cmd.out",
			StderrPath:         "/var/lib/maestro/ssh/fake-run/fake-command/cmd.err",
			ExitCodePath:       "/var/lib/maestro/ssh/fake-run/fake-command/cmd.exit",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("newBashActivityResult() = %#v, want %#v", got, want)
	}
}

func TestExecuteCommandReturnsNodeLocalArtifacts(t *testing.T) {
	t.Parallel()

	module := cancellationWorkflowTestModule()
	module.featureFlags = featureflags.NewMockFeatureFlags(nil)
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	want := &command.ExecuteCommandArtifacts{
		ExecutionDirectory: "/var/lib/maestro/ssh/fake-run/fake-command",
		StdoutPath:         "/var/lib/maestro/ssh/fake-run/fake-command/cmd.out",
		StderrPath:         "/var/lib/maestro/ssh/fake-run/fake-command/cmd.err",
		ExitCodePath:       "/var/lib/maestro/ssh/fake-run/fake-command/cmd.exit",
	}
	environment.RegisterActivityWithOptions(
		func(context.Context, bashActivityArgs) (*bashActivityResult, error) {
			return &bashActivityResult{Artifacts: want}, nil
		},
		activity.RegisterOptions{Name: "ssh/bash"},
	)
	var got *command.ExecuteCommandResult
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		got, err = module.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			Command:  "true",
			Hostname: "host.example",
		})
		return err
	})

	if err := environment.GetWorkflowError(); err != nil {
		t.Fatalf("ExecuteCommand() error = %v", err)
	}
	if got == nil || !reflect.DeepEqual(got.Artifacts, want) {
		t.Errorf("ExecuteCommand() artifacts = %#v, want %#v", got, want)
	}
}
