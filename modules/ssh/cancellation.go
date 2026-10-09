// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

const (
	defaultCancellationGracePeriod               = 5 * time.Second
	cancellationProbeInterval                    = 100 * time.Millisecond
	cancellationCleanupExecutionMargin           = time.Minute
	cancellationCleanupRetryMargin               = 2 * time.Minute
	cancellationRequestedFileName                = "cancel.requested"
	processIdentityFileName                      = "cmd.identity"
	cancellationCleanupActivityName              = "cancel_bash"
	cancellationCleanupOutcomeNoProcess          = "no_process"
	cancellationCleanupOutcomeAlreadyCompleted   = "already_completed"
	cancellationCleanupOutcomeAlreadyStopped     = "already_stopped"
	cancellationCleanupOutcomeTerminated         = "terminated"
	cancellationCleanupOutcomeKilled             = "killed"
	cancellationCleanupOutcomeConnectionFailure  = "connection_failure"
	cancellationCleanupOutcomeExecutionFailure   = "execution_failure"
	cancellationCleanupOutcomeTerminationFailure = "termination_failure"
)

func bashManagementDirectory(baseDirectory, runID, activityID, executionHandle string) (string, error) {
	if executionHandle == "" {
		return filepath.Join(baseDirectory, runID, activityID), nil
	}
	parsedHandle, err := uuid.Parse(executionHandle)
	if err != nil || parsedHandle.String() != executionHandle {
		return "", fmt.Errorf("invalid SSH execution handle")
	}
	return filepath.Join(baseDirectory, runID, executionHandle), nil
}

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
	managementDirectory, err := bashManagementDirectory(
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

	executor := &sshBashExecutor{client: client, logger: activity.GetLogger(ctx)}
	result, err := executor.executeCommandDirectly(ctx, renderTerminationCommandWithGrace(managementDirectory, args.KeepDescendantsAlive, args.CancellationGracePeriod))
	if err != nil {
		if sa.metrics != nil {
			sa.metrics.RecordCancellationCleanup(ctx, cancellationCleanupOutcomeExecutionFailure)
		}
		return nil, fmt.Errorf("execute SSH cancellation cleanup: %w", err)
	}
	outcome := strings.TrimSpace(result.Stdout)
	if result.ExitCode != 0 {
		if sa.metrics != nil {
			sa.metrics.RecordCancellationCleanup(ctx, cancellationCleanupOutcomeTerminationFailure)
		}
		return nil, temporal.NewNonRetryableApplicationError(
			"remote command cancellation cleanup failed",
			nonretryableErrorTypeSSHCleanupFailed,
			fmt.Errorf("cleanup exited with status %d: %s", result.ExitCode, strings.TrimSpace(result.Stderr)),
		)
	}
	switch outcome {
	case cancellationCleanupOutcomeNoProcess,
		cancellationCleanupOutcomeAlreadyCompleted,
		cancellationCleanupOutcomeAlreadyStopped,
		cancellationCleanupOutcomeTerminated,
		cancellationCleanupOutcomeKilled:
	default:
		if sa.metrics != nil {
			sa.metrics.RecordCancellationCleanup(ctx, cancellationCleanupOutcomeExecutionFailure)
		}
		return nil, temporal.NewNonRetryableApplicationError(
			"remote command cancellation cleanup returned an invalid outcome",
			nonretryableErrorTypeSSHCleanupFailed,
			fmt.Errorf("invalid cleanup outcome"),
		)
	}
	if sa.metrics != nil {
		sa.metrics.RecordCancellationCleanup(ctx, outcome)
	}
	return &cancelBashActivityResult{Outcome: outcome}, nil
}

func renderTerminationCommand(managementDirectory string, keepDescendantsAlive bool) string {
	return renderTerminationCommandWithGrace(managementDirectory, keepDescendantsAlive, 0)
}

func renderTerminationCommandWithGrace(managementDirectory string, keepDescendantsAlive bool, gracePeriod time.Duration) string {
	if gracePeriod <= 0 {
		gracePeriod = defaultCancellationGracePeriod
	}
	graceAttempts := int((gracePeriod + cancellationProbeInterval - 1) / cancellationProbeInterval)
	quotedDirectory := command.ShellQuote(managementDirectory)
	target := `target="-$pid"`
	probe := `
	ps -eo pgid=,sess=,stat= | awk -v pgid="$pid" -v session="$expected_session" '
		$1 == pgid && $3 !~ /^Z/ { found=1; if ($2 != session) mismatch=1 }
		END { if (mismatch) exit 2; exit found ? 0 : 1 }
	'
	status=$?
	[ "$status" -eq 1 ] && return 1
	[ "$status" -eq 0 ] || return 2
	if [ -r "/proc/$pid/stat" ] || ps -p "$pid" >/dev/null 2>&1; then
		current_session=$(ps -o sess= -p "$pid" 2>/dev/null | tr -d ' ')
		current_started=$(read_process_started "$pid") || return 2
		[ "$current_session" = "$expected_session" ] && [ "$current_started" = "$expected_started" ] || return 2
	fi
	return 0`
	if keepDescendantsAlive {
		target = `target="$pid"`
		probe = `
	state=$(ps -o stat= -p "$pid" 2>/dev/null) || return 1
	case "$state" in Z*) return 1 ;; esac
	current_session=$(ps -o sess= -p "$pid" 2>/dev/null | tr -d ' ')
	current_started=$(read_process_started "$pid") || return 2
	[ "$current_session" = "$expected_session" ] && [ "$current_started" = "$expected_started" ] || return 2
	return 0`
	}
	return fmt.Sprintf(`management_directory=%s
pid_file="$management_directory/cmd.pid"
identity_file="$management_directory/%s"
exit_file="$management_directory/cmd.exit"
directory_created=false
prelaunch_file="$management_directory/cancel.prelaunch"
if ! mkdir -p "$(dirname "$management_directory")"; then
	printf 'ssh_cancel_cleanup_directory_failed\n' >&2
	exit 1
fi
if mkdir "$management_directory" 2>/dev/null; then
	directory_created=true
	if ! (umask 0077; printf 'cancel\n' > "$prelaunch_file"); then
		printf 'ssh_cancel_cleanup_tombstone_failed\n' >&2
		exit 1
	fi
elif [ ! -d "$management_directory" ]; then
	printf 'ssh_cancel_cleanup_directory_failed\n' >&2
	exit 1
fi
cancel_tmp="$management_directory/.cancel.requested.$$"
if ! (umask 0077; printf 'cancel\n' > "$cancel_tmp") || ! mv -f "$cancel_tmp" "$management_directory/%s"; then
	rm -f "$cancel_tmp"
	printf 'ssh_cancel_cleanup_tombstone_failed\n' >&2
	exit 1
fi
attempt=0
while [ "$attempt" -lt 50 ] && { [ ! -s "$pid_file" ] || [ ! -s "$identity_file" ]; }; do
	attempt=$((attempt + 1))
	sleep 0.1
done
if [ ! -s "$pid_file" ] || [ ! -s "$identity_file" ]; then
	if [ "$directory_created" = true ] || [ -s "$prelaunch_file" ]; then
		printf 'no_process\n'
		exit 0
	fi
	printf 'ssh_cancel_cleanup_missing_pid\n' >&2
	exit 1
fi
pid=$(cat "$pid_file")
case "$pid" in
	''|*[!0-9]*|0) printf 'ssh_cancel_cleanup_invalid_pid\n' >&2; exit 1 ;;
esac
IFS='|' read -r identity_pid expected_session expected_started < "$identity_file"
if [ "$identity_pid" != "$pid" ] || [ -z "$expected_session" ] || [ -z "$expected_started" ]; then
	printf 'ssh_cancel_cleanup_invalid_identity\n' >&2
	exit 1
fi
read_process_started() {
	process_pid=$1
	if [ -r "/proc/$process_pid/stat" ]; then
		process_stat=$(cat "/proc/$process_pid/stat") || return 1
		process_stat=${process_stat##*) }
		set -- $process_stat
		[ "$#" -ge 20 ] || return 1
		printf 'proc:%%s\n' "${20}"
		return 0
	fi
	process_started=$(ps -o lstart= -p "$process_pid" 2>/dev/null) || return 1
	printf 'ps:%%s\n' "$process_started"
}
%s
probe_target() {
	%s
}
probe_target
status=$?
if [ "$status" -eq 1 ]; then
	if [ -s "$exit_file" ]; then
		printf 'already_completed\n'
	else
		printf 'already_stopped\n'
	fi
	exit 0
fi
if [ "$status" -ne 0 ]; then
	printf 'ssh_cancel_cleanup_identity_mismatch\n' >&2
	exit 1
fi
kill -TERM -- "$target" 2>/dev/null || true
attempt=0
while [ "$attempt" -lt %d ]; do
	probe_target
	status=$?
	if [ "$status" -eq 1 ]; then
		printf 'terminated\n'
		exit 0
	fi
	if [ "$status" -ne 0 ]; then
		printf 'ssh_cancel_cleanup_identity_mismatch\n' >&2
		exit 1
	fi
	attempt=$((attempt + 1))
	sleep 0.1
done
kill -KILL -- "$target" 2>/dev/null || true
attempt=0
while [ "$attempt" -lt 50 ]; do
	probe_target
	status=$?
	if [ "$status" -eq 1 ]; then
		printf 'killed\n'
		exit 0
	fi
	if [ "$status" -ne 0 ]; then
		printf 'ssh_cancel_cleanup_identity_mismatch\n' >&2
		exit 1
	fi
	attempt=$((attempt + 1))
	sleep 0.1
done
printf 'ssh_cancel_cleanup_survived_kill\n' >&2
exit 1
`, quotedDirectory, processIdentityFileName, cancellationRequestedFileName, target, probe, graceAttempts)
}
