// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sshexec

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/execartifacts"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/shellquote"
)

// Names of the files one invocation writes into its management directory. The
// launch template spells them literally; TestNodeFileNamesMatchTemplates pins
// the two spellings together.
const (
	cancellationRequestedFileName = "cancel.requested"
	processIdentityFileName       = "cmd.identity"
	pidFileName                   = "cmd.pid"
	stdoutFileName                = "cmd.out"
	stderrFileName                = "cmd.err"
	exitCodeFileName              = "cmd.exit"
)

const (
	defaultCancellationGracePeriod = 5 * time.Second
	cancellationProbeInterval      = 100 * time.Millisecond
)

// NetworkLatencyBucketBoundaries are the histogram buckets (seconds, 10ms to
// 5min) both SSH modules use for connection-establishment latency, shared so
// their dashboards stay comparable.
var NetworkLatencyBucketBoundaries = []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 180, 240, 300}

// Outcomes TerminationCommand prints on stdout. Anything else is a failure.
const (
	OutcomeNoProcess        = "no_process"
	OutcomeAlreadyCompleted = "already_completed"
	OutcomeAlreadyStopped   = "already_stopped"
	OutcomeTerminated       = "terminated"
	OutcomeKilled           = "killed"
)

// IsCleanupOutcome reports whether a cleanup script's stdout is an outcome
// TerminationCommand can print; anything else means it did not finish.
func IsCleanupOutcome(outcome string) bool {
	switch outcome {
	case OutcomeNoProcess, OutcomeAlreadyCompleted, OutcomeAlreadyStopped, OutcomeTerminated, OutcomeKilled:
		return true
	}
	return false
}

// KillCommand renders the kill both modules run when a user timeout expires.
// The launcher writes the process group ID (not $$) to the pid file, so
// "kill -- -PGID" takes the whole group; keepDescendantsAlive signals only the
// leader. Unlike TerminationCommand it neither checks process identity nor
// escalates to SIGKILL — the activity fails permanently either way.
func KillCommand(managementDirectory string, keepDescendantsAlive bool) string {
	target := `-"$(cat "$pid_file")"`
	if keepDescendantsAlive {
		target = `"$(cat "$pid_file")"`
	}
	return fmt.Sprintf(`pid_file=%s/%s; if [ -f "$pid_file" ]; then kill -- %s 2>/dev/null; fi`,
		shellquote.Quote(managementDirectory), pidFileName, target)
}

// Paths exists so callers report where an invocation's output landed instead
// of copying file contents into workflow history.
func Paths(managementDirectory string) execartifacts.Artifacts {
	return execartifacts.Artifacts{
		ExecutionDirectory: managementDirectory,
		StdoutPath:         filepath.Join(managementDirectory, stdoutFileName),
		StderrPath:         filepath.Join(managementDirectory, stderrFileName),
		ExitCodePath:       filepath.Join(managementDirectory, exitCodeFileName),
	}
}

// ManagementDirectory derives the directory one invocation owns. executionHandle
// must be a UUID so a caller-supplied value cannot escape baseDirectory; an
// empty handle falls back to activityID, which changes between attempts.
func ManagementDirectory(baseDirectory, runID, activityID, executionHandle string) (string, error) {
	if executionHandle == "" {
		return filepath.Join(baseDirectory, runID, activityID), nil
	}
	parsedHandle, err := uuid.Parse(executionHandle)
	if err != nil || parsedHandle.String() != executionHandle {
		return "", fmt.Errorf("invalid SSH execution handle")
	}
	return filepath.Join(baseDirectory, runID, executionHandle), nil
}

//go:embed termination_session.sh
var sessionTerminationScript string

// TerminationCommand renders the POSIX shell script that stops the invocation in
// managementDirectory and prints one of the Outcome constants. It writes the
// cancellation tombstone first so a launch racing this cleanup never starts, and
// matches the recorded session and start time before signalling to avoid killing
// an unrelated process that reused the PID. keepDescendantsAlive signals only the
// launched process rather than its whole dedicated session. gracePeriod is how long
// the script waits after SIGTERM before escalating to SIGKILL; zero or negative
// keeps the default.
func TerminationCommand(managementDirectory string, keepDescendantsAlive bool, gracePeriod time.Duration) string {
	if gracePeriod <= 0 {
		gracePeriod = defaultCancellationGracePeriod
	}
	graceAttempts := int((gracePeriod + cancellationProbeInterval - 1) / cancellationProbeInterval)
	quotedDirectory := shellquote.Quote(managementDirectory)
	target := sessionTerminationScript
	probe := `probe_session; return $?`
	if keepDescendantsAlive {
		target = `target="$pid"
signal_target() { kill -"$1" -- "$target" 2>/dev/null || true; }`
		probe = `
	state=$(ps -o stat= -p "$pid" 2>/dev/null) || return 1
	case "$state" in Z*) return 1 ;; esac
	current_session=$(ps -o sess= -p "$pid" 2>/dev/null | tr -d ' ')
	if current_started=$(read_process_started "$pid") &&
		[ "$current_session" = "$expected_session" ] && [ "$current_started" = "$expected_started" ]; then
		return 0
	fi
	if [ -r "/proc/$pid/stat" ] || ps -p "$pid" >/dev/null 2>&1; then
		return 2
	fi
	continue`
	}
	return fmt.Sprintf(`management_directory=%s
pid_file="$management_directory/%s"
identity_file="$management_directory/%s"
exit_file="$management_directory/%s"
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
	# A process can exit between the liveness and identity reads. Recheck
	# liveness once in that case; a live process with a changed identity
	# still fails closed before any signal is sent.
	for identity_probe_attempt in 1 2; do
		%s
	done
	return 2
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
if ! signal_target TERM; then
    printf 'ssh_cancel_cleanup_identity_mismatch\n' >&2
    exit 1
fi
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
if ! signal_target KILL; then
    printf 'ssh_cancel_cleanup_identity_mismatch\n' >&2
    exit 1
fi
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
    if ! signal_target KILL; then
        printf 'ssh_cancel_cleanup_identity_mismatch\n' >&2
        exit 1
    fi
    attempt=$((attempt + 1))
    sleep 0.1
done
printf 'ssh_cancel_cleanup_survived_kill\n' >&2
exit 1
`, quotedDirectory, pidFileName, processIdentityFileName, exitCodeFileName, cancellationRequestedFileName, target, probe, graceAttempts)
}

// CleanupFailureKind says which step of RunCleanup failed. Callers choose
// their metric label and whether to retry from the kind rather than from the
// error text: the kinds are finer than the labels callers record, and only
// CleanupFailureExecute means no exit status came back from the host.
type CleanupFailureKind string

const (
	// CleanupFailureNone accompanies a nil error.
	CleanupFailureNone CleanupFailureKind = ""
	// CleanupFailureExecute means no exit status came back: the script may not
	// have started, or may still be running. It is the only kind callers retry.
	CleanupFailureExecute CleanupFailureKind = "execute"
	// CleanupFailureExitStatus means the remote shell ended with a non-zero
	// status: the script refused or failed to stop the process, or was itself
	// killed. The process may still be running.
	CleanupFailureExitStatus CleanupFailureKind = "exit_status"
	// CleanupFailureInvalidOutcome means the shell exited 0 but its trimmed
	// stdout is not one of the Outcome constants.
	CleanupFailureInvalidOutcome CleanupFailureKind = "invalid_outcome"
)

// RunCleanup runs the termination script for managementDirectory through
// executor and classifies the result. A nil error comes with the outcome the
// script printed, one of the Outcome constants; otherwise kind names the step
// that failed and err is its cause. Recording the metric and building the
// Temporal error stay with the callers: each module has its own counter and
// its own error type. See TerminationCommand for keepDescendantsAlive and
// gracePeriod.
func RunCleanup(
	ctx context.Context,
	executor *Executor,
	managementDirectory string,
	keepDescendantsAlive bool,
	gracePeriod time.Duration,
) (outcome string, kind CleanupFailureKind, err error) {
	result, err := executor.ExecuteDirectly(ctx, TerminationCommand(managementDirectory, keepDescendantsAlive, gracePeriod))
	if err != nil {
		return "", CleanupFailureExecute, err
	}
	if result.ExitCode != 0 {
		return "", CleanupFailureExitStatus, fmt.Errorf("cleanup exited with status %d: %s", result.ExitCode, strings.TrimSpace(result.Stderr))
	}
	// The script ends every outcome with a newline, which IsCleanupOutcome
	// rejects.
	outcome = strings.TrimSpace(result.Stdout)
	if !IsCleanupOutcome(outcome) {
		return "", CleanupFailureInvalidOutcome, errors.New("invalid cleanup outcome")
	}
	return outcome, CleanupFailureNone, nil
}
