// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type unlockGPUServicesArgs struct {
	nodeID   NodeID
	services []string
}

type unlockGPUServicesResult struct{}

// unlockGPUServicesImpl unmasks, enables, and starts the specified services.
// It returns any error encountered during the process.
// The input should be the list of services previously locked by lockGPUServicesImpl.
func unlockGPUServicesImpl(ctx workflow.Context, m *Module, args *unlockGPUServicesArgs) (*unlockGPUServicesResult, error) {
	// We are reversing the order for unlocking to ensure dependencies that are needed are unlocked before
	// trying to unlock the service. For example, dgcm-exporter needs several services up and running before it can
	// start. If they aren't up, it actually blocks the starting of it and causing the workflow to be stuck
	for i := len(args.services) - 1; i >= 0; i-- {
		service := args.services[i]
		// Unmask service
		_, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.nodeID),
			Command: "sudo",
			Args:    []string{"systemctl", "unmask", service},
		})
		if err != nil {
			return nil, fmt.Errorf("failed to unmask service %s on node %s: %w", service, args.nodeID, err)
		}

		// Enable service
		_, err = m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.nodeID),
			Command: "sudo",
			Args:    []string{"systemctl", "enable", service},
		})
		if err != nil {
			return nil, fmt.Errorf("failed to enable service %s on node %s: %w", service, args.nodeID, err)
		}

		// Start service
		_, err = m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.nodeID),
			Command: "sudo",
			Args:    []string{"systemctl", "start", service},
		})
		if err != nil {
			return nil, fmt.Errorf("failed to start service %s on node %s: %w", service, args.nodeID, err)
		}
	}

	return &unlockGPUServicesResult{}, nil
}
