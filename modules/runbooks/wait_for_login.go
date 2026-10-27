// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// WaitForLoginArgs contains the arguments for waiting for SSH login availability.
type WaitForLoginArgs struct {
	config       *ClusterConfig
	nodeID       NodeID
	pollInterval time.Duration // Time between login attempts (default 1 min)
	maxAttempts  int           // Maximum number of login attempts (default 20)
}

// WaitForLoginResult contains the result of the login wait operation.
type WaitForLoginResult struct {
	// LoginAvailable indicates whether SSH login is available
	LoginAvailable bool
	// Attempts is the number of attempts made before success (or failure)
	Attempts int
}

// waitForLoginImpl polls until the node accepts SSH login.
// Uses a simple "id" command to verify login capability.
func waitForLoginImpl(ctx workflow.Context, m *Module, args *WaitForLoginArgs) (*WaitForLoginResult, error) {
	// Set defaults
	pollInterval := args.pollInterval
	if pollInterval == 0 {
		pollInterval = 1 * time.Minute
	}

	maxAttempts := args.maxAttempts
	if maxAttempts == 0 {
		maxAttempts = 20 // 20 minutes with 1 min interval
	}

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		// Try to execute a simple command to verify login
		result, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.nodeID),
			Command: "id",
		})

		// Check if the command succeeded
		if err == nil && result != nil && result.ExitCode == 0 {
			return &WaitForLoginResult{
				LoginAvailable: true,
				Attempts:       attempt,
			}, nil
		}

		// Wait before next attempt (unless this is the last attempt)
		if attempt < maxAttempts {
			if err := workflow.Sleep(ctx, pollInterval); err != nil {
				return nil, fmt.Errorf("failed to sleep during login poll: %w", err)
			}
		}
	}

	// Login never became available
	return &WaitForLoginResult{
		LoginAvailable: false,
		Attempts:       maxAttempts,
	}, nil
}
