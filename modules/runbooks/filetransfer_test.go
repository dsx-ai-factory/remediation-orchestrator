// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"testing"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/filetransfer"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type recordingFiletransfer struct {
	args     []filetransfer.UploadDirectoryArgs
	err      error
	onUpload func(filetransfer.UploadDirectoryArgs)
}

type recordingCommandExecutor struct {
	calls []command.ExecuteCommandArgs
}

func (e *recordingCommandExecutor) ExecuteCommand(_ workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	e.calls = append(e.calls, args)
	return &command.ExecuteCommandResult{}, nil
}

func (*recordingCommandExecutor) WaitForResponse(_ workflow.Context, _ command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return &command.WaitForResponseResult{Reachable: true}, nil
}

func (f *recordingFiletransfer) UploadDirectory(_ workflow.Context, args filetransfer.UploadDirectoryArgs) error {
	f.args = append(f.args, args)
	if f.onUpload != nil {
		f.onUpload(args)
	}
	return f.err
}

func TestNewModuleAllowsMissingFiletransfer(t *testing.T) {
	t.Parallel()

	m, err := NewModule(
		&ModuleConfig{},
		commandtest.NewMockCommandExecutor(nil),
		&mockRegistry{},
		&featureflags.Module{},
		nil,
		nil,
		nil,
		nil,
		"test-datacenter",
		worker.NewMockWorker(),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	if m.filetransfer != nil {
		t.Fatalf("NewModule() filetransfer = %T, want nil", m.filetransfer)
	}
}

func TestNewModuleInjectsFiletransfer(t *testing.T) {
	t.Parallel()

	filetransferModule := &filetransfer.Module{}
	m, err := NewModule(
		&ModuleConfig{},
		commandtest.NewMockCommandExecutor(nil),
		&mockRegistry{},
		&featureflags.Module{},
		nil,
		filetransferModule,
		nil,
		nil,
		"test-datacenter",
		worker.NewMockWorker(),
	)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	if m.filetransfer != filetransferModule {
		t.Fatalf("NewModule() filetransfer = %T, want injected module", m.filetransfer)
	}
}
