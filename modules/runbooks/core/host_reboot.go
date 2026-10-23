// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package core

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// RebootOptions defers polling policy reads until after version selection.
// Both callbacks are required and must be workflow-safe.
type RebootOptions struct {
	PollInterval func() time.Duration
	// PollCount must be supplied; it can select a history-versioned retry limit.
	PollCount func(workflow.Context) int
}

// MaxDuration evaluates the retry limit at the workflow call site.
func (o RebootOptions) MaxDuration(ctx workflow.Context) time.Duration {
	return time.Duration(o.PollCount(ctx)) * o.PollInterval()
}

// PollRebootResult distinguishes SSH reachability from confirmed reboot completion.
type PollRebootResult struct {
	Reachable       bool
	RebootConfirmed bool // Reachable AND uptime confirms a reboot occurred after rebootIssuedAt
}

// PollReboot preserves versioned reachability and reboot verification semantics.
// The required nodeID and rebootIssuedAt callbacks are evaluated when used; in
// particular uptime confirmation reads both after WaitForResponse completes.
func PollReboot(ctx workflow.Context, executor command.CommandExecutor, nodeID func() string, options RebootOptions, rebootIssuedAt func() time.Time) (*PollRebootResult, error) {
	// Version 2 adds an uptime check after SSH response to confirm the reboot occurred.
	// Version 1 uses WaitForResponse without uptime check (kept for in-flight workflow compat).
	// DefaultVersion uses the legacy count-based polling for in-flight workflow compatibility.
	version := workflow.GetVersion(ctx, "poll_reboot_wait_for_response", workflow.DefaultVersion, 2)

	switch version {
	case workflow.DefaultVersion:
		return PollRebootLegacy(ctx, executor, nodeID, options)
	case 1:
		// WaitForResponse without uptime check - preserved for in-flight workflows at version 1.
		result, err := executor.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       nodeID(),
			PollInterval: options.PollInterval(),
			MaxDuration:  options.MaxDuration(ctx),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to wait for node response: %w", err)
		}
		return &PollRebootResult{Reachable: result.Reachable, RebootConfirmed: result.Reachable}, nil
	case 2:
		result, err := executor.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       nodeID(),
			PollInterval: options.PollInterval(),
			MaxDuration:  options.MaxDuration(ctx),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to wait for node response: %w", err)
		}
		if result.Reachable {
			if err := VerifyRebootUptime(ctx, executor, nodeID(), rebootIssuedAt()); err != nil {
				return &PollRebootResult{Reachable: true, RebootConfirmed: false}, nil
			}
		}
		return &PollRebootResult{Reachable: result.Reachable, RebootConfirmed: result.Reachable}, nil
	}
	panic(fmt.Sprintf("unexpected version %v for poll_reboot_wait_for_response", version))
}

// PollRebootLegacy preserves reachability and reboot verification semantics.
func PollRebootLegacy(ctx workflow.Context, executor command.CommandExecutor, nodeID func() string, options RebootOptions) (*PollRebootResult, error) {
	maxAttempts := options.PollCount(ctx)
	pollInterval := options.PollInterval()

	for attempt := 0; attempt < maxAttempts; attempt++ {
		result, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  nodeID(),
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

// VerifyRebootUptime requires the reported uptime to be younger than the reboot request.
func VerifyRebootUptime(ctx workflow.Context, executor command.CommandExecutor, nodeID string, rebootIssuedAt time.Time) error {
	result, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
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
