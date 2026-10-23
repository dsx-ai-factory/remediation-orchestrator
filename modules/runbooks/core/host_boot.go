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
	"strings"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// WaitBootResult reports the last POST code and whether boot completed or stalled.
type WaitBootResult struct {
	// Booted indicates whether the node successfully reached the target POST code
	Booted bool
	// PostCode is the last observed POST code
	PostCode string
	// StuckDetected indicates if the POST code was unchanged between polls
	StuckDetected bool
}

func (r *WaitBootResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"booted":         scriptrt.MakeStarValue("Whether the node successfully booted.", r.Booted),
		"post_code":      scriptrt.MakeStarValue("The last observed POST code.", r.PostCode),
		"stuck_detected": scriptrt.MakeStarValue("Whether the boot was detected as stuck.", r.StuckDetected),
	}
}

// EnsureBootResult reports the boot outcome across restart attempts.
type EnsureBootResult struct {
	// Booted indicates whether the node successfully booted
	Booted bool
	// PostCode is the last observed POST code
	PostCode string
	// Attempts is the number of boot attempts made
	Attempts int
}

func (r *EnsureBootResult) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"booted":    scriptrt.MakeStarValue("Whether the node successfully booted.", r.Booted),
		"post_code": scriptrt.MakeStarValue("The last observed POST code.", r.PostCode),
		"attempts":  scriptrt.MakeStarValue("The number of boot attempts made.", r.Attempts),
	}
}

// WaitForLoginResult reports login availability and the number of probes attempted.
type WaitForLoginResult struct {
	// LoginAvailable indicates whether SSH login is available
	LoginAvailable bool
	// Attempts is the number of attempts made before success (or failure)
	Attempts int
}

// GracefulShutdownResult reports whether shutdown was initiated.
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

// EnhancedPowerCycleResult describes the power-cycle outcome and any observed failure.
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

const (
	OutcomeNodeOnline = "NodeOnline" // SSH verified
	OutcomePoweredOn  = "PoweredOn"  // Power on succeeded
	OutcomePoweredOff = "PoweredOff" // Power off succeeded, power on failed
	OutcomeFailed     = "Failed"     // Initial steps failed
)

const (
	FailureReasonBmcUnreachable      = "BmcUnreachable"
	FailureReasonUnknownInitialState = "UnknownInitialState"
	FailureReasonPowerOffFailed      = "PowerOffFailed"
	FailureReasonPowerOnFailed       = "PowerOnFailed"
	FailureReasonLoginTimeout        = "LoginTimeout"
)

type (
	// BootOptions fixes the polling contract without selecting a hardware-specific query.
	BootOptions struct {
		PollInterval time.Duration
		MaxPolls     int
		// TargetPost is the caller-selected POST code indicating successful boot.
		TargetPost string
	}
	// EnsureBootOptions controls retry policy independently of power transport.
	EnsureBootOptions struct {
		BootOptions
		MaxRetries int
	}
	// LoginOptions controls SSH reachability polling.
	LoginOptions struct {
		PollInterval time.Duration
		MaxAttempts  int
	}
	// PowerCycleOperations keeps hardware leaves separate from power-cycle policy.
	PowerCycleOperations struct {
		Read        func(workflow.Context) (*GetPowerStateResult, error)
		Set         func(workflow.Context, string) error
		LegacyLogin func(workflow.Context) (*WaitForLoginResult, error)
	}
)

// WaitBoot polls a caller-selected POST query after each delay. TargetPost and post
// are required; this function does not select a hardware-specific success code.
func WaitBoot(ctx workflow.Context, options BootOptions, post func(workflow.Context) (string, error)) (*WaitBootResult, error) {
	pollInterval := options.PollInterval
	if pollInterval == 0 {
		pollInterval = 5 * time.Minute
	}

	maxPolls := options.MaxPolls
	if maxPolls == 0 {
		maxPolls = 4 // 20 minutes total with 5 min interval
	}

	targetPost := options.TargetPost

	previousPost := ""

	for poll := 0; poll < maxPolls; poll++ {
		if err := workflow.Sleep(ctx, pollInterval); err != nil {
			return nil, fmt.Errorf("failed to sleep during boot poll: %w", err)
		}

		postResult, err := post(ctx)
		if err != nil {
			// POST code query failed - might be temporary, continue polling
			continue
		}

		currentPost := postResult

		if currentPost == targetPost {
			return &WaitBootResult{
				Booted:        true,
				PostCode:      currentPost,
				StuckDetected: false,
			}, nil
		}

		// Check if the POST code is stuck (hasn't changed since last poll)
		if currentPost == previousPost && previousPost != "" {
			return &WaitBootResult{
				Booted:        false,
				PostCode:      currentPost,
				StuckDetected: true,
			}, nil
		}

		previousPost = currentPost
	}

	return &WaitBootResult{
		Booted:        false,
		PostCode:      previousPost,
		StuckDetected: false,
	}, nil
}

// EnsureBoot retries a caller-selected boot check and restart operation.
// Wait errors consume an attempt without a restart; restart errors skip the settle delay.
func EnsureBoot(ctx workflow.Context, options EnsureBootOptions, wait func(workflow.Context, BootOptions) (*WaitBootResult, error), restart func(workflow.Context) error) (*EnsureBootResult, error) {
	maxRetries := options.MaxRetries
	if maxRetries == 0 {
		maxRetries = 3
	}

	pollInterval := options.PollInterval
	if pollInterval == 0 {
		pollInterval = 5 * time.Minute
	}

	maxPolls := options.MaxPolls
	if maxPolls == 0 {
		maxPolls = 4
	}

	targetPost := options.TargetPost

	var lastPostCode string

	for attempt := 1; attempt <= maxRetries; attempt++ {
		bootResult, err := wait(ctx, BootOptions{PollInterval: pollInterval, MaxPolls: maxPolls, TargetPost: targetPost})
		if err != nil {
			// Error during boot wait - might be recoverable
			continue
		}

		lastPostCode = bootResult.PostCode

		// Check if boot was successful
		if bootResult.Booted {
			return &EnsureBootResult{
				Booted:   true,
				PostCode: lastPostCode,
				Attempts: attempt,
			}, nil
		}

		// If stuck or timed out, try a force restart (unless this is the last attempt)
		if attempt < maxRetries {
			err := restart(ctx)
			if err != nil {
				// Log but continue - the restart might still work
				continue
			}

			// Give the system a moment after restart before polling again
			if err := workflow.Sleep(ctx, 30*time.Second); err != nil {
				return nil, fmt.Errorf("failed to sleep after force restart: %w", err)
			}
		}
	}

	return &EnsureBootResult{
		Booted:   false,
		PostCode: lastPostCode,
		Attempts: maxRetries,
	}, nil
}

// WaitForLogin probes login immediately, then waits between unsuccessful attempts.
// nodeID is required and evaluated for each probe, preserving late caller updates.
func WaitForLogin(ctx workflow.Context, executor command.CommandExecutor, nodeID func() string, options LoginOptions) (*WaitForLoginResult, error) {
	pollInterval := options.PollInterval
	if pollInterval == 0 {
		pollInterval = 1 * time.Minute
	}

	maxAttempts := options.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 20 // 20 minutes with 1 min interval
	}

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		result, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			NodeID:  nodeID(),
			Command: "id",
		})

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

	return &WaitForLoginResult{
		LoginAvailable: false,
		Attempts:       maxAttempts,
	}, nil
}

// GracefulShutdown accepts connection failures expected during shutdown and
// otherwise preserves the command error or nonzero exit details.
func GracefulShutdown(ctx workflow.Context, executor command.CommandExecutor, nodeID string) (*GracefulShutdownResult, error) {
	result, err := executor.ExecuteCommand(ctx, command.ExecuteCommandArgs{
		NodeID:  nodeID,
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

// EnhancedPowerCycle reports partial progress when a power or login step fails.
// nodeID and waitForLogin are required and evaluated when used; callbacks may
// update caller-owned inputs between steps. LegacyLogin is used only for histories
// preceding the response-wait version marker.
func EnhancedPowerCycle(ctx workflow.Context, executor command.CommandExecutor, nodeID func() string, waitForLogin func() bool, operations PowerCycleOperations) (*EnhancedPowerCycleResult, error) {
	result := &EnhancedPowerCycleResult{
		Outcome:           OutcomeFailed,
		InitialPowerState: "Unknown",
		FinalPowerState:   "Unknown",
	}

	powerStateResult, err := operations.Read(ctx)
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

	if powerStateResult.State == "On" {
		err = operations.Set(ctx, "ForceOff")
		if err != nil {
			result.FailureReason = FailureReasonPowerOffFailed
			result.Message = fmt.Sprintf("Failed to force power off: %v", err)
			return result, nil
		}

		if err = workflow.Sleep(ctx, 5*time.Minute); err != nil {
			result.Message = fmt.Sprintf("Sleep interrupted after power off: %v", err)
			return result, nil
		}
		verifyOffResult, verifyOffErr := operations.Read(ctx)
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

	err = operations.Set(ctx, "On")
	if err != nil {
		result.FailureReason = FailureReasonPowerOnFailed
		result.Message = fmt.Sprintf("Failed to power on: %v", err)
		return result, nil
	}

	if err = workflow.Sleep(ctx, 5*time.Minute); err != nil {
		result.Message = fmt.Sprintf("Sleep interrupted after power on: %v", err)
		return result, nil
	}
	verifyPowerResult, verifyErr := operations.Read(ctx)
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

	if err = workflow.Sleep(ctx, 20*time.Minute); err != nil {
		result.Message = fmt.Sprintf("Sleep interrupted during boot wait: %v", err)
		return result, nil
	}

	if !waitForLogin() {
		result.Message = "Power cycle complete (login not verified)"
		return result, nil
	}

	// Version 2 adds an uptime check after WaitForResponse to confirm the reboot occurred.
	// Version 1 uses WaitForResponse without uptime check (kept for in-flight workflow compat).
	// DefaultVersion uses the legacy login callback without an uptime check.
	version := workflow.GetVersion(ctx, "enhanced_power_cycle_wait_for_response", workflow.DefaultVersion, 2)

	var loginAvailable bool
	var loginAttempts int
	switch version {
	case workflow.DefaultVersion:
		loginResult, loginErr := operations.LegacyLogin(ctx)
		if loginErr != nil {
			result.FailureReason = FailureReasonLoginTimeout
			result.Message = fmt.Sprintf("Login wait error: %v", loginErr)
			return result, nil
		}
		loginAvailable = loginResult.LoginAvailable
		loginAttempts = loginResult.Attempts
	case 1:
		// WaitForResponse without uptime check - preserved for in-flight workflows at version 1.
		loginResult, loginErr := executor.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       nodeID(),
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
		loginResult, loginErr := executor.WaitForResponse(ctx, command.WaitForResponseArgs{
			NodeID:       nodeID(),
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
			if err := VerifyRebootUptime(ctx, executor, nodeID(), rebootIssuedAt); err != nil {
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

	result.Outcome = OutcomeNodeOnline
	result.LoginAvailable = true
	result.FailureReason = ""
	result.Message = "Power cycle complete, node online"
	return result, nil
}
