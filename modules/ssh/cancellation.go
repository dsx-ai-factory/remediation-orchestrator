// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ssh

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/sshexec"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const (
	cancellationCleanupExecutionMargin = time.Minute
	cancellationCleanupRetryMargin     = 2 * time.Minute
	cancellationCleanupActivityName    = "cancel_bash"
	// Classifications this side records; the remote script never prints them.
	cancellationCleanupOutcomeConnectionFailure  = "connection_failure"
	cancellationCleanupOutcomeExecutionFailure   = "execution_failure"
	cancellationCleanupOutcomeTerminationFailure = "termination_failure"
)

func newBashExecutionHandle(ctx workflow.Context) (string, error) {
	encoded := workflow.SideEffect(ctx, func(workflow.Context) interface{} {
		return uuid.NewString()
	})
	var handle string
	if err := encoded.Get(&handle); err != nil {
		return "", fmt.Errorf("decode SSH execution handle: %w", err)
	}
	return handle, nil
}

func waitForActivityCancellation(options *workflow.ActivityOptions) {
	options.WaitForCancellation = true
}

func (m *Module) executeVersionedBash(
	ctx workflow.Context,
	changeID string,
	legacyArgs bashActivityArgs,
	args bashActivityArgs,
) (*bashActivityResult, error) {
	if workflow.GetVersion(ctx, changeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return m.bashFn(ctx, legacyArgs).Get(ctx)
	}

	executionHandle, err := newBashExecutionHandle(ctx)
	if err != nil {
		return nil, err
	}
	args.ExecutionHandle = executionHandle
	result, err := m.bashFn(ctx, args, waitForActivityCancellation).Get(ctx)
	if err == nil {
		return result, nil
	}
	if !isWorkflowCancellation(ctx, err) {
		return nil, err
	}

	cleanupCtx, _ := workflow.NewDisconnectedContext(ctx)
	cleanupResult, cleanupErr := m.cancelBashFn(cleanupCtx, cancelBashActivityArgs{
		Host:                    args.Host,
		ExecutionHandle:         executionHandle,
		KeepDescendantsAlive:    args.KeepDescendantsAlive,
		CancellationGracePeriod: args.CancellationGracePeriod,
		ClientOptionsName:       args.ClientOptionsName,
		UseTeleport:             args.UseTeleport,
		TeleportNodeID:          args.TeleportNodeID,
	}, cancellationCleanupActivityOptions(args.CancellationGracePeriod)...).Get(cleanupCtx)
	if cleanupErr != nil {
		workflow.GetLogger(ctx).Error("SSH cancellation cleanup failed",
			"execution_handle", executionHandle,
			"error", cleanupErr,
		)
		return nil, temporal.NewNonRetryableApplicationError(
			"SSH cancellation cleanup failed",
			nonretryableErrorTypeSSHCleanupFailed,
			cleanupErr,
			cancellationCleanupFailureDetails{
				ExecutionHandle:       executionHandle,
				FailureType:           nonretryableErrorTypeSSHCleanupFailed,
				CancellationRequested: true,
			},
		)
	}
	workflow.GetLogger(ctx).Info("SSH cancellation cleanup completed",
		"execution_handle", executionHandle,
		"outcome", cleanupResult.Outcome,
	)
	return nil, ctx.Err()
}

func cancellationCleanupActivityOptions(gracePeriod time.Duration) []temporalutil.ActivityOption {
	if gracePeriod <= 0 {
		return nil
	}
	startToCloseTimeout := gracePeriod + cancellationCleanupExecutionMargin
	scheduleToCloseTimeout := startToCloseTimeout + cancellationCleanupRetryMargin
	return []temporalutil.ActivityOption{
		func(options *workflow.ActivityOptions) {
			options.StartToCloseTimeout = startToCloseTimeout
			options.ScheduleToCloseTimeout = scheduleToCloseTimeout
		},
	}
}

func isWorkflowCancellation(ctx workflow.Context, err error) bool {
	return temporal.IsCanceledError(err) || temporal.IsCanceledError(ctx.Err())
}

func (sa *sshActivities) cancelBashActivity(ctx context.Context, args cancelBashActivityArgs) (*cancelBashActivityResult, error) {
	if sa.metrics != nil {
		sa.metrics.RecordActivityStart(ctx)
		defer sa.metrics.RecordActivityEnd(ctx)
	}

	activityInfo := activity.GetInfo(ctx)
	managementDirectory, err := sshexec.ManagementDirectory(
		sa.config.ExecutionManagementDirectory,
		activityInfo.WorkflowExecution.RunID,
		activityInfo.ActivityID,
		args.ExecutionHandle,
	)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(
			"invalid SSH cancellation cleanup request",
			nonretryableErrorTypeSSHCleanupFailed,
			err,
		)
	}

	client, closeClient, err := sa.makeClientToHost(ctx, args.Host, args.ClientOptionsName, args.UseTeleport, args.TeleportNodeID)
	if err != nil {
		if sa.metrics != nil {
			sa.metrics.RecordCancellationCleanup(ctx, cancellationCleanupOutcomeConnectionFailure)
		}
		return nil, fmt.Errorf("connect for SSH cancellation cleanup: %w", err)
	}
	defer closeClient()

	executor := &sshexec.Executor{Client: client, Logger: activity.GetLogger(ctx)}
	outcome, kind, err := sshexec.RunCleanup(ctx, executor, managementDirectory, args.KeepDescendantsAlive, args.CancellationGracePeriod)
	switch kind {
	case sshexec.CleanupFailureNone:
		// Success continues below the switch, where the outcome is recorded.
	case sshexec.CleanupFailureExecute:
		if sa.metrics != nil {
			sa.metrics.RecordCancellationCleanup(ctx, cancellationCleanupOutcomeExecutionFailure)
		}
		return nil, fmt.Errorf("execute SSH cancellation cleanup: %w", err)
	case sshexec.CleanupFailureExitStatus:
		if sa.metrics != nil {
			sa.metrics.RecordCancellationCleanup(ctx, cancellationCleanupOutcomeTerminationFailure)
		}
		return nil, temporal.NewNonRetryableApplicationError(
			"remote command cancellation cleanup failed",
			nonretryableErrorTypeSSHCleanupFailed,
			err,
		)
	default:
		// default, not CleanupFailureInvalidOutcome: a kind added later must
		// fail the activity instead of being recorded as an outcome.
		if sa.metrics != nil {
			sa.metrics.RecordCancellationCleanup(ctx, cancellationCleanupOutcomeExecutionFailure)
		}
		return nil, temporal.NewNonRetryableApplicationError(
			"remote command cancellation cleanup returned an invalid outcome",
			nonretryableErrorTypeSSHCleanupFailed,
			err,
		)
	}
	if sa.metrics != nil {
		sa.metrics.RecordCancellationCleanup(ctx, outcome)
	}
	return &cancelBashActivityResult{Outcome: outcome}, nil
}
