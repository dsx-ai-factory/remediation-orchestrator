// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// GracefulShutdownArgs contains the arguments for graceful OS shutdown.
type GracefulShutdownArgs struct {
	config *ClusterConfig
	nodeID NodeID
}

// GracefulShutdownResult contains the result of the graceful shutdown attempt.
type GracefulShutdownResult struct {
	// Initiated indicates whether the shutdown command was successfully sent
	// Note: The connection may drop before we get confirmation, which is expected
	Initiated bool
}

func (r *GracefulShutdownResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"initiated": scriptrt.MakeStarValue("Whether the shutdown command was successfully initiated.", r.Initiated),
	}
}

// gracefulShutdownImpl attempts to gracefully shut down the host via OS command.
// This runs "sudo shutdown -h now" on the target node.
// Note: The connection may be terminated before we receive a response, which is expected behavior.
func gracefulShutdownImpl(ctx workflow.Context, m *Module, args *GracefulShutdownArgs) (*GracefulShutdownResult, error) {
	// Execute shutdown command directly on the node
	result, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  string(args.nodeID),
		Command: "sudo",
		Args:    []string{"shutdown", "-h", "now"},
	})
	// Connection reset/closed errors are expected when the system shuts down
	// These should be treated as success
	if err != nil {
		errStr := err.Error()
		if isConnectionError(errStr) {
			return &GracefulShutdownResult{
				Initiated: true,
			}, nil
		}
		return nil, fmt.Errorf("failed to initiate graceful shutdown: %w", err)
	}

	// If we got a response, check the exit code
	// Exit code 0 or connection issues are both acceptable
	if result == nil {
		// No result but no error either - treat as success (connection may have dropped)
		return &GracefulShutdownResult{
			Initiated: true,
		}, nil
	}
	if result.ExitCode != 0 {
		// Some systems may return non-zero when shutdown is already in progress
		// Check if the message indicates shutdown is happening
		if strings.Contains(result.Stderr, "shutdown") || strings.Contains(result.Stdout, "shutdown") {
			return &GracefulShutdownResult{
				Initiated: true,
			}, nil
		}
		return nil, fmt.Errorf("graceful shutdown failed with exit code %d: %s", result.ExitCode, result.Stderr)
	}

	return &GracefulShutdownResult{
		Initiated: true,
	}, nil
}

// isConnectionError checks if the error indicates a connection was reset/closed
// which is expected during shutdown.
func isConnectionError(errStr string) bool {
	connectionErrors := []string{
		"connection reset",
		"connection closed",
		"broken pipe",
		"EOF",
		"connection refused",
		"no route to host",
		"network is unreachable",
	}

	errLower := strings.ToLower(errStr)
	for _, connErr := range connectionErrors {
		if strings.Contains(errLower, strings.ToLower(connErr)) {
			return true
		}
	}
	return false
}
