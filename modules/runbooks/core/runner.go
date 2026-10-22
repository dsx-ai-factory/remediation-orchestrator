// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package core provides runner orchestration without registering a module.
package core

import (
	"fmt"
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

// RunnerRetry bounds command attempts and the workflow timers between them.
// Callers supply their operation's policy; no retries or defaults are implicit.
type RunnerRetry struct {
	MaxAttempts   int
	InitialDelay  time.Duration
	BackoffFactor float64
}

// ExecuteRunner executes a supplied command without acquiring an executable or
// interpreting its CLI. evaluate receives the untouched result and error, elapsed
// attempt duration, and zero-based attempt number. It returns whether to retry;
// a terminal error stops immediately. beforeRetry can observe each pending timer.
// The command executor retains responsibility for activity and transport retries.
func ExecuteRunner(ctx workflow.Context, executor command.CommandExecutor, invocation command.ExecuteCommandArgs, retry RunnerRetry,
	beforeRetry func(workflow.Context, int, time.Duration),
	evaluate func(workflow.Context, *command.ExecuteCommandResult, error, time.Duration, int) (bool, error),
) error {
	delay := retry.InitialDelay
	for attempt := 0; attempt < retry.MaxAttempts; attempt++ {
		if attempt > 0 {
			if beforeRetry != nil {
				beforeRetry(ctx, attempt, delay)
			}
			if err := workflow.Sleep(ctx, delay); err != nil {
				return fmt.Errorf("failed to sleep before retry: %w", err)
			}
			delay = time.Duration(float64(delay) * retry.BackoffFactor)
		}
		started := workflow.Now(ctx)
		result, err := executor.ExecuteCommand(ctx, invocation)
		duration := workflow.Now(ctx).Sub(started)
		again, evaluationErr := evaluate(ctx, result, err, duration, attempt)
		if evaluationErr != nil {
			return evaluationErr
		}
		if !again {
			return nil
		}
	}
	return fmt.Errorf("exhausted all retry attempts")
}

// PrepareRunner checks a supplied executable, acquires it only if needed, and
// performs setup. The caller owns acquisition, version and credential policy;
// this sequence neither selects an artifact service nor resolves secrets.
func PrepareRunner(ctx workflow.Context, executable string,
	check func(workflow.Context, string) (bool, error),
	acquire func(workflow.Context, string) error,
	setup func(workflow.Context, string) error,
) error {
	valid, err := check(ctx, executable)
	if err != nil {
		return err
	}
	if !valid {
		if err := acquire(ctx, executable); err != nil {
			return err
		}
	}
	return setup(ctx, executable)
}
