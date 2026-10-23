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
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
)

type (
	// PowerCyclePlan builds each invocation and reads its delay at the execution point.
	// All callbacks are required and must be workflow-safe.
	PowerCyclePlan struct {
		Off, On func() command.ExecuteCommandArgs
		Wait    func() time.Duration
	}
	// PowerResetPlan builds its invocation after password preparation and reads the
	// delay after execution. Command and Wait are required and must be workflow-safe.
	PowerResetPlan struct {
		Command func() command.ExecuteCommandArgs
		// ExitError optionally supplies an operation-specific nonzero-exit error.
		ExitError func(int) error
		Wait      func() time.Duration
	}
)

// CyclePower owns feature gating, reset order, settling, and reboot confirmation.
func CyclePower(ctx workflow.Context, executor command.CommandExecutor, flags featureflags.FeatureFlagGetter, reset func(workflow.Context) error, prepare func(workflow.Context) (PowerCyclePlan, error), poll func(workflow.Context, time.Time) (*PollRebootResult, error)) (bool, error) {
	version := workflow.GetVersion(ctx, "power_ops_feature_flag", workflow.DefaultVersion, 1)
	if version == 1 {
		if err := flags.PollUntilFlagDisabled(ctx, featureflags.NoPowerOpsFlag); err != nil {
			return false, fmt.Errorf("failed to check if no power ops flag is disabled: %w", err)
		}
	}
	if err := reset(ctx); err != nil {
		return false, err
	}
	plan, err := prepare(ctx)
	if err != nil {
		return false, err
	}
	issued := workflow.Now(ctx)
	workflow.Sleep(ctx, plan.Wait())
	off, err := executor.ExecuteCommand(ctx, plan.Off())
	if err != nil {
		return false, err
	}
	if off.ExitCode != 0 {
		return false, fmt.Errorf("chassis power off failed")
	}
	workflow.Sleep(ctx, plan.Wait())
	on, err := executor.ExecuteCommand(ctx, plan.On())
	if err != nil {
		return false, err
	}
	if on.ExitCode != 0 {
		return false, fmt.Errorf("chassis power on failed")
	}
	result, err := poll(ctx, issued)
	if err != nil {
		return false, fmt.Errorf("failed to poll for reboot: %w", err)
	}
	return result.RebootConfirmed, nil
}

// ResetPower keeps password preparation after host resolution and preserves error details.
func ResetPower(ctx workflow.Context, executor command.CommandExecutor, flags featureflags.FeatureFlagGetter, prepare func(workflow.Context) (PowerResetPlan, error), password func(workflow.Context), poll func(workflow.Context, time.Time) (*PollRebootResult, error)) (bool, error) {
	version := workflow.GetVersion(ctx, "power_ops_feature_flag", workflow.DefaultVersion, 1)
	if version == 1 {
		if err := flags.PollUntilFlagDisabled(ctx, featureflags.NoPowerOpsFlag); err != nil {
			return false, fmt.Errorf("failed to check if no power ops flag is disabled: %w", err)
		}
	}
	plan, err := prepare(ctx)
	if err != nil {
		return false, err
	}
	password(ctx)
	issued := workflow.Now(ctx)
	result, err := executor.ExecuteCommand(ctx, plan.Command())
	if err != nil {
		return false, fmt.Errorf("failed to execute power reset command: %w", err)
	}
	if result.ExitCode != 0 {
		if plan.ExitError != nil {
			return false, plan.ExitError(result.ExitCode)
		}
		return false, fmt.Errorf("chassis power reset failed with exit code %d", result.ExitCode)
	}
	if sleepErr := workflow.Sleep(ctx, plan.Wait()); sleepErr != nil {
		return false, fmt.Errorf("failed to wait for reboot: %w", sleepErr)
	}
	resultPoll, err := poll(ctx, issued)
	if err != nil {
		return false, fmt.Errorf("failed to poll for reboot: %w", err)
	}
	return resultPoll.RebootConfirmed, nil
}

// ResetBMC keeps best-effort password preparation before resolving the control host.
func ResetBMC(ctx workflow.Context, executor command.CommandExecutor, password func(workflow.Context), prepare func(workflow.Context) (command.ExecuteCommandArgs, error), recovery func() time.Duration) error {
	password(ctx)
	invocation, err := prepare(ctx)
	if err != nil {
		return err
	}
	result, err := executor.ExecuteCommand(ctx, invocation)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return fmt.Errorf("mc reset cold failed")
	}
	if err := workflow.Sleep(ctx, recovery()); err != nil {
		return fmt.Errorf("failed to sleep after BMC reset: %w", err)
	}
	return nil
}
