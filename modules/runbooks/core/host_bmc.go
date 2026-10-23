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
)

// VerifyBMCOffline interprets failed probes as the expected offline state.
func VerifyBMCOffline(ctx workflow.Context, executor command.CommandExecutor, invocation command.ExecuteCommandArgs) bool {
	r, err := executor.ExecuteCommand(ctx, invocation)
	return err != nil || r == nil || r.ExitCode != 0
}

// VerifyBMCOnline rebuilds the supplied probe each attempt, including the final unsuccessful delay.
func VerifyBMCOnline(ctx workflow.Context, executor command.CommandExecutor, invocation func() command.ExecuteCommandArgs, interval time.Duration, attempts int) (bool, error) {
	if interval == 0 {
		interval = 10 * time.Second
	}
	if attempts == 0 {
		attempts = 30
	}
	for i := 0; i < attempts; i++ {
		r, err := executor.ExecuteCommand(ctx, invocation())
		if err == nil && r != nil && r.ExitCode == 0 {
			return true, nil
		}
		if err := workflow.Sleep(ctx, interval); err != nil {
			return false, fmt.Errorf("failed to sleep during BMC online poll: %w", err)
		}
	}
	return false, nil
}

// ChangePowerState preserves the response/error contract for an explicit invocation.
func ChangePowerState(ctx workflow.Context, executor command.CommandExecutor, invocation command.ExecuteCommandArgs, operation string) error {
	r, err := executor.ExecuteCommand(ctx, invocation)
	if err != nil {
		return fmt.Errorf("failed to execute power %s command: %w", operation, err)
	}
	if r == nil {
		return fmt.Errorf("power %s command returned nil result", operation)
	}
	if r.ExitCode != 0 {
		return fmt.Errorf("chassis power %s failed with exit code %d: %s", operation, r.ExitCode, r.Stderr)
	}
	return nil
}

// ResetBMCPassword resolves the user before changing credentials and enabling the account.
func ResetBMCPassword(ctx workflow.Context, executor command.CommandExecutor, lookup command.ExecuteCommandArgs, reset, enable func(string) command.ExecuteCommandArgs) error {
	user, err := executor.ExecuteCommand(ctx, lookup)
	if err != nil {
		return fmt.Errorf("executing ipmitool command: %w", err)
	}
	id := strings.TrimSpace(user.Stdout)
	if id == "" {
		return fmt.Errorf("PW Reset: Failed to read BMC account user ID")
	}
	changed, err := executor.ExecuteCommand(ctx, reset(id))
	if err != nil {
		return fmt.Errorf("executing ipmitool command: %w", err)
	}
	if changed.ExitCode != 0 {
		return fmt.Errorf("PW Reset: Failed to set BMC account password")
	}
	enabled, err := executor.ExecuteCommand(ctx, enable(id))
	if err != nil {
		return fmt.Errorf("executing ipmitool command: %w", err)
	}
	if enabled.ExitCode != 0 {
		return fmt.Errorf("PW Reset: Failed to enable BMC account")
	}
	return nil
}

var ValidPowerStates = []string{"On", "Off", "ForceOff", "GracefulShutdown", "ForceRestart"}

// IsValidPowerState checks the supplied allowed-state policy.
func IsValidPowerState(state string, allowed []string) bool {
	for _, valid := range allowed {
		if strings.EqualFold(state, valid) {
			return true
		}
	}
	return false
}

func MapStateToIPMICommand(state string) string {
	switch strings.ToLower(state) {
	case "on":
		return "on"
	case "off", "forceoff":
		return "off"
	case "gracefulshutdown":
		return "soft"
	case "forcerestart":
		return "reset"
	default:
		return "status"
	}
}
