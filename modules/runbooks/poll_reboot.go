// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// PollRebootArgs contains the arguments for the poll reboot runbook
type PollRebootArgs struct {
	config         *ClusterConfig
	NodeID         NodeID
	ClusterID      ClusterID
	rebootIssuedAt time.Time // when the reboot command was sent; used to verify uptime
}

// PollRebootResult contains the result of the poll reboot runbook
type PollRebootResult struct {
	Reachable       bool
	RebootConfirmed bool // Reachable AND uptime confirms a reboot occurred after rebootIssuedAt
}

// pollReboot polls a node to check if it has rebooted successfully.
func pollReboot(ctx workflow.Context, m *Module, args *PollRebootArgs) (*PollRebootResult, error) {
	// Version 2 adds an uptime check after SSH response to confirm the reboot occurred.
	// Version 1 uses WaitForResponse without uptime check (kept for in-flight workflow compat).
	// DefaultVersion uses the legacy count-based polling for in-flight workflow compatibility.
	version := workflow.GetVersion(ctx, "poll_reboot_wait_for_response", workflow.DefaultVersion, 2)

	switch version {
	case workflow.DefaultVersion:
		return pollRebootLegacy(ctx, m, args)
	case 1:
		// WaitForResponse without uptime check - preserved for in-flight workflows at version 1.
		result, err := m.command.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       string(args.NodeID),
			PollInterval: args.config.GetRebootPollInterval(),
			MaxDuration:  args.config.GetRebootMaxDuration(ctx),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to wait for node response: %w", err)
		}
		return &PollRebootResult{Reachable: result.Reachable, RebootConfirmed: result.Reachable}, nil
	case 2:
		result, err := m.command.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       string(args.NodeID),
			PollInterval: args.config.GetRebootPollInterval(),
			MaxDuration:  args.config.GetRebootMaxDuration(ctx),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to wait for node response: %w", err)
		}
		if result.Reachable {
			if err := verifyRebootUptime(ctx, m, args.NodeID, args.rebootIssuedAt); err != nil {
				return &PollRebootResult{Reachable: true, RebootConfirmed: false}, nil
			}
		}
		return &PollRebootResult{Reachable: result.Reachable, RebootConfirmed: result.Reachable}, nil
	}
	panic(fmt.Sprintf("unexpected version %v for poll_reboot_wait_for_response", version))
}

// pollRebootLegacy is the original count-based polling implementation.
// Kept for backward compatibility with in-flight workflows.
func pollRebootLegacy(ctx workflow.Context, m *Module, args *PollRebootArgs) (*PollRebootResult, error) {
	maxAttempts := args.config.GetRebootPollCount(ctx)
	pollInterval := args.config.GetRebootPollInterval()

	for attempt := 0; attempt < maxAttempts; attempt++ {
		result, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  string(args.NodeID),
			Command: "echo",
			Args:    []string{"test"},
		})
		if err == nil && result.ExitCode == 0 {
			return &PollRebootResult{Reachable: true, RebootConfirmed: true}, nil
		}
		if err := workflow.Sleep(ctx, pollInterval); err != nil {
			return nil, fmt.Errorf("sleep interrupted: %w", err)
		}
	}

	return &PollRebootResult{Reachable: false, RebootConfirmed: false}, nil
}

// verifyRebootUptime confirms that a node's uptime is consistent with a recent reboot.
// It reads /proc/uptime and checks that the uptime is less than the time elapsed since
// the reboot command was issued. If the node's uptime is older than that, it did not reboot.
func verifyRebootUptime(ctx workflow.Context, m *Module, nodeID NodeID, rebootIssuedAt time.Time) error {
	result, err := m.command.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  string(nodeID),
		Command: "cat",
		Args:    []string{"/proc/uptime"},
	})
	if err != nil {
		return fmt.Errorf("failed to read /proc/uptime: %w", err)
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("cat /proc/uptime exited with code %d: %s", result.ExitCode, result.Stderr)
	}

	fields := strings.Fields(result.Stdout)
	if len(fields) == 0 {
		return fmt.Errorf("unexpected /proc/uptime output: %q", result.Stdout)
	}
	uptimeSeconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return fmt.Errorf("failed to parse /proc/uptime %q: %w", fields[0], err)
	}

	uptime := time.Duration(uptimeSeconds * float64(time.Second))
	elapsed := workflow.Now(ctx).Sub(rebootIssuedAt)
	if uptime >= elapsed {
		return fmt.Errorf("uptime %v is not less than time since reboot was issued (%v): reboot may not have occurred",
			uptime.Round(time.Second), elapsed.Round(time.Second))
	}
	return nil
}
