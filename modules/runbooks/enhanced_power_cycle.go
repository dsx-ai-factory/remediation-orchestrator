// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// Outcome constants
const (
	OutcomeNodeOnline = "NodeOnline" // SSH verified
	OutcomePoweredOn  = "PoweredOn"  // Power on succeeded
	OutcomePoweredOff = "PoweredOff" // Power off succeeded, power on failed
	OutcomeFailed     = "Failed"     // Initial steps failed
)

// FailureReason constants
const (
	FailureReasonBmcUnreachable      = "BmcUnreachable"
	FailureReasonUnknownInitialState = "UnknownInitialState"
	FailureReasonPowerOffFailed      = "PowerOffFailed"
	FailureReasonPowerOnFailed       = "PowerOnFailed"
	FailureReasonLoginTimeout        = "LoginTimeout"
)

// EnhancedPowerCycleArgs contains arguments for enhanced power cycle.
type EnhancedPowerCycleArgs struct {
	config       *ClusterConfig
	nodeID       NodeID
	waitForLogin bool
}

// EnhancedPowerCycleResult contains the power cycle operation result.
type EnhancedPowerCycleResult struct {
	Outcome           string
	FailureReason     string
	InitialPowerState string
	FinalPowerState   string
	BootAttempts      int
	LoginAvailable    bool
	Message           string
}

func (r *EnhancedPowerCycleResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"outcome":             scriptrt.MakeStarValue("Primary outcome: NodeOnline, PoweredOn, PoweredOff, or Failed.", r.Outcome),
		"failure_reason":      scriptrt.MakeStarValue("Reason for failure if applicable.", r.FailureReason),
		"initial_power_state": scriptrt.MakeStarValue("Power state observed at start.", r.InitialPowerState),
		"final_power_state":   scriptrt.MakeStarValue("Power state observed at end.", r.FinalPowerState),
		"boot_attempts":       scriptrt.MakeStarValue("Number of boot attempts.", r.BootAttempts),
		"login_available":     scriptrt.MakeStarValue("Whether SSH login was verified.", r.LoginAvailable),
		"message":             scriptrt.MakeStarValue("Human-readable summary.", r.Message),
	}
}

// enhancedPowerCycleImpl performs a power cycle: force off → verify off → power on → verify on → wait boot → verify SSH
func enhancedPowerCycleImpl(ctx workflow.Context, m *Module, args *EnhancedPowerCycleArgs) (*EnhancedPowerCycleResult, error) {
	result := &EnhancedPowerCycleResult{
		Outcome:           OutcomeFailed,
		InitialPowerState: "Unknown",
		FinalPowerState:   "Unknown",
	}

	// Get initial power state
	powerStateResult, err := m.getPowerStateImpl(ctx, m, &GetPowerStateArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if err != nil {
		result.FailureReason = FailureReasonBmcUnreachable
		result.Message = fmt.Sprintf("Failed to query initial power state: %v", err)
		return result, nil
	}
	result.InitialPowerState = powerStateResult.State

	if powerStateResult.State != "On" && powerStateResult.State != "Off" {
		result.FailureReason = FailureReasonUnknownInitialState
		result.Message = fmt.Sprintf("Unexpected initial power state: %s", powerStateResult.State)
		return result, nil
	}

	rebootIssuedAt := workflow.Now(ctx)

	// Force power off if currently on
	if powerStateResult.State == "On" {
		_, err = m.setPowerStateImpl(ctx, m, &SetPowerStateArgs{
			config: args.config,
			nodeID: args.nodeID,
			State:  "ForceOff",
		})
		if err != nil {
			result.FailureReason = FailureReasonPowerOffFailed
			result.Message = fmt.Sprintf("Failed to force power off: %v", err)
			return result, nil
		}

		// Verify power is off
		if err = workflow.Sleep(ctx, 5*time.Minute); err != nil {
			result.Message = fmt.Sprintf("Sleep interrupted after power off: %v", err)
			return result, nil
		}
		verifyOffResult, verifyOffErr := m.getPowerStateImpl(ctx, m, &GetPowerStateArgs{
			config: args.config,
			nodeID: args.nodeID,
		})
		if verifyOffErr != nil {
			result.FailureReason = FailureReasonPowerOffFailed
			result.Message = fmt.Sprintf("Failed to verify power off: %v", verifyOffErr)
			return result, nil
		}
		if verifyOffResult.State != "Off" {
			result.FailureReason = FailureReasonPowerOffFailed
			result.Message = fmt.Sprintf("Expected Off, got %s", verifyOffResult.State)
			return result, nil
		}
	}
	result.Outcome = OutcomePoweredOff

	// Power on
	_, err = m.setPowerStateImpl(ctx, m, &SetPowerStateArgs{
		config: args.config,
		nodeID: args.nodeID,
		State:  "On",
	})
	if err != nil {
		result.FailureReason = FailureReasonPowerOnFailed
		result.Message = fmt.Sprintf("Failed to power on: %v", err)
		return result, nil
	}

	// Verify power is on
	if err = workflow.Sleep(ctx, 5*time.Minute); err != nil {
		result.Message = fmt.Sprintf("Sleep interrupted after power on: %v", err)
		return result, nil
	}
	verifyPowerResult, verifyErr := m.getPowerStateImpl(ctx, m, &GetPowerStateArgs{
		config: args.config,
		nodeID: args.nodeID,
	})
	if verifyErr != nil {
		result.FailureReason = FailureReasonPowerOnFailed
		result.Message = fmt.Sprintf("Failed to verify power on: %v", verifyErr)
		return result, nil
	}
	if verifyPowerResult.State != "On" {
		result.FailureReason = FailureReasonPowerOnFailed
		result.Message = fmt.Sprintf("Expected On, got %s", verifyPowerResult.State)
		return result, nil
	}
	result.Outcome = OutcomePoweredOn
	result.FinalPowerState = "On"
	result.BootAttempts = 1

	// Wait for boot
	if err = workflow.Sleep(ctx, 20*time.Minute); err != nil {
		result.Message = fmt.Sprintf("Sleep interrupted during boot wait: %v", err)
		return result, nil
	}

	// Wait for SSH login (if requested)
	if !args.waitForLogin {
		result.Message = "Power cycle complete (login not verified)"
		return result, nil
	}

	// Version 2 adds an uptime check after WaitForResponse to confirm the reboot occurred.
	// Version 1 uses WaitForResponse without uptime check (kept for in-flight workflow compat).
	// DefaultVersion uses waitForLoginImpl without uptime check (kept for in-flight workflow compat).
	version := workflow.GetVersion(ctx, "enhanced_power_cycle_wait_for_response", workflow.DefaultVersion, 2)

	var loginAvailable bool
	var loginAttempts int
	switch version {
	case workflow.DefaultVersion:
		loginResult, loginErr := m.waitForLoginImpl(ctx, m, &WaitForLoginArgs{
			config: args.config,
			nodeID: args.nodeID,
		})
		if loginErr != nil {
			result.FailureReason = FailureReasonLoginTimeout
			result.Message = fmt.Sprintf("Login wait error: %v", loginErr)
			return result, nil
		}
		loginAvailable = loginResult.LoginAvailable
		loginAttempts = loginResult.Attempts
	case 1:
		// WaitForResponse without uptime check - preserved for in-flight workflows at version 1.
		loginResult, loginErr := m.command.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       string(args.nodeID),
			PollInterval: 1 * time.Minute,
			MaxDuration:  20 * time.Minute,
		})
		if loginErr != nil {
			result.FailureReason = FailureReasonLoginTimeout
			result.Message = fmt.Sprintf("Login wait error: %v", loginErr)
			return result, nil
		}
		loginAvailable = loginResult.Reachable
		loginAttempts = loginResult.Attempts
	case 2:
		loginResult, loginErr := m.command.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       string(args.nodeID),
			PollInterval: 1 * time.Minute,
			MaxDuration:  20 * time.Minute,
		})
		if loginErr != nil {
			result.FailureReason = FailureReasonLoginTimeout
			result.Message = fmt.Sprintf("Login wait error: %v", loginErr)
			return result, nil
		}
		loginAvailable = loginResult.Reachable
		loginAttempts = loginResult.Attempts
		if loginAvailable {
			if err := verifyRebootUptime(ctx, m, args.nodeID, rebootIssuedAt); err != nil {
				result.FailureReason = FailureReasonLoginTimeout
				result.Message = err.Error()
				return result, nil
			}
		}
	}

	if !loginAvailable {
		result.FailureReason = FailureReasonLoginTimeout
		result.Message = fmt.Sprintf("SSH not available after %d attempts", loginAttempts)
		return result, nil
	}

	// Success
	result.Outcome = OutcomeNodeOnline
	result.LoginAvailable = true
	result.FailureReason = ""
	result.Message = "Power cycle complete, node online"
	return result, nil
}
