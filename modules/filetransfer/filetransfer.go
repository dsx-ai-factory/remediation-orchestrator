// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package filetransfer

import (
	"fmt"
	"log/slog"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/objectstore"
)

// ModuleName is the public name of the file transfer module.
const ModuleName = "filetransfer"

type commandExecutor interface {
	ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error)
}

type writePresignedPostCreator interface {
	CreateWritePresignedPost(ctx workflow.Context, path string, duration time.Duration) (*objectstore.PresignedPost, error)
}

// ModuleConfig configures the file transfer module. Transfer credentials and
// provider settings are owned by the objectstore dependency.
type ModuleConfig struct{}

// Validate validates the file transfer module configuration.
func (ModuleConfig) Validate() error {
	return nil
}

// Module uploads node-local files through short-lived object-store grants.
type Module struct {
	command     commandExecutor
	objectstore writePresignedPostCreator
}

// NewModule creates a file transfer module with its point-of-use dependencies.
func NewModule(config *ModuleConfig, commandModule commandExecutor, objectstoreModule writePresignedPostCreator) (*Module, error) {
	if config == nil {
		return nil, fmt.Errorf("module config is required")
	}
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("invalid module config: %w", err)
	}
	if commandModule == nil {
		return nil, fmt.Errorf("command module is required")
	}
	if objectstoreModule == nil {
		return nil, fmt.Errorf("objectstore module is required")
	}

	return &Module{
		command:     commandModule,
		objectstore: objectstoreModule,
	}, nil
}

// Doc describes the file transfer module.
func (*Module) Doc() string {
	return "This module provides utilities for transferring files from nodes to object storage."
}

// ToStarDict exposes file transfer operations to Starlark workflows.
func (m *Module) ToStarDict(_ *scriptrt.Session, _ *slog.Logger) scriptrt.StarDict {
	return scriptrt.StarDict{
		"upload_directory": scriptrt.MakeStarFn(
			"Upload regular files from a node-local directory to an object-store prefix. "+
				"Example: filetransfer.upload_directory(node.node_id, '/var/log/diagnostics', 'uploads/diagnostics').",
			[]scriptrt.Param{
				{Name: "node_id", Doc: "Node ID containing the source directory."},
				{Name: "directory", Doc: "Absolute non-root source directory on the node."},
				{Name: "prefix", Doc: "Logical object-store prefix for uploaded files."},
				{Name: "clear_after_success", Doc: "Remove source-directory children after every upload succeeds.", Optional: true, Default: false},
			},
			[]scriptrt.Return{},
			func(ctx workflow.Context, nodeID, directory, prefix string, clearAfterSuccess bool) error {
				return m.UploadDirectory(ctx, UploadDirectoryArgs{
					NodeID:            nodeID,
					Directory:         directory,
					Prefix:            prefix,
					ClearAfterSuccess: clearAfterSuccess,
				})
			},
		),
	}
}
