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
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker/workertest"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
)

func TestTerminationCommandStopsRemoteProcessAfterTerm(t *testing.T) {
	command := exec.Command("tail", "-f", "/dev/null")
	if err := command.Start(); err != nil {
		t.Fatalf("start process: %v", err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})

	managementDirectory := t.TempDir()
	writeManagedProcessIdentity(t, managementDirectory, command.Process.Pid)
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(managementDirectory, true)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != cancellationCleanupOutcomeTerminated {
		t.Fatalf("termination outcome = %q, want %q", got, cancellationCleanupOutcomeTerminated)
	}
}

func TestTerminationCommandWaitsForKillToTakeEffect(t *testing.T) {
	command := exec.Command("bash", "-c", `trap '' TERM; exec tail -f /dev/null`)
	if err := command.Start(); err != nil {
		t.Fatalf("start process: %v", err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})

	managementDirectory := t.TempDir()
	writeManagedProcessIdentity(t, managementDirectory, command.Process.Pid)
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(managementDirectory, true)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != cancellationCleanupOutcomeKilled {
		t.Fatalf("termination outcome = %q, want %q", got, cancellationCleanupOutcomeKilled)
	}
}

func TestTerminationCommandStopsRemoteProcessGroup(t *testing.T) {
	command := exec.Command("tail", "-f", "/dev/null")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatalf("start process group: %v", err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})

	managementDirectory := t.TempDir()
	writeManagedProcessIdentity(t, managementDirectory, command.Process.Pid)
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(managementDirectory, false)).CombinedOutput()
	if err != nil {
		t.Fatalf("process-group termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != cancellationCleanupOutcomeTerminated {
		t.Fatalf("process-group termination outcome = %q, want %q", got, cancellationCleanupOutcomeTerminated)
	}
}

func TestTerminationCommandTreatsMissingDirectoryAsNoProcess(t *testing.T) {
	managementDirectory := filepath.Join(t.TempDir(), "not-created")
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(managementDirectory, false)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != cancellationCleanupOutcomeNoProcess {
		t.Fatalf("termination outcome = %q, want %q", got, cancellationCleanupOutcomeNoProcess)
	}
	if _, err := os.Stat(filepath.Join(managementDirectory, cancellationRequestedFileName)); err != nil {
		t.Fatalf("cancellation tombstone was not persisted before reporting no process: %v", err)
	}
}

func TestTerminationCommandFailsWhenLaunchedProcessHasNoPID(t *testing.T) {
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(t.TempDir(), false)).CombinedOutput()
	if err == nil {
		t.Fatalf("termination command output = %q, want missing-PID failure", result)
	}
	if !strings.Contains(string(result), "ssh_cancel_cleanup_missing_pid") {
		t.Fatalf("termination command output = %q, want bounded missing-PID classification", result)
	}
}

func TestTerminationCommandDoesNotTrustCompletedFileWithLiveProcessGroup(t *testing.T) {
	command := exec.Command("tail", "-f", "/dev/null")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatalf("start process group: %v", err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})

	managementDirectory := t.TempDir()
	writeManagedProcessIdentity(t, managementDirectory, command.Process.Pid)
	if err := os.WriteFile(filepath.Join(managementDirectory, "cmd.exit"), []byte("0\n"), 0o600); err != nil {
		t.Fatalf("write completed marker: %v", err)
	}
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(managementDirectory, false)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got == cancellationCleanupOutcomeAlreadyCompleted {
		t.Fatalf("termination outcome = %q, must prove the process group stopped despite cmd.exit", got)
	}
}

func TestTerminationCommandRejectsStaleProcessIdentity(t *testing.T) {
	command := exec.Command("tail", "-f", "/dev/null")
	if err := command.Start(); err != nil {
		t.Fatalf("start process: %v", err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})

	managementDirectory := t.TempDir()
	if err := os.WriteFile(filepath.Join(managementDirectory, "cmd.pid"), []byte(strconv.Itoa(command.Process.Pid)), 0o600); err != nil {
		t.Fatalf("write PID file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(managementDirectory, processIdentityFileName), []byte(strconv.Itoa(command.Process.Pid)+"|stale-session|stale-start\n"), 0o600); err != nil {
		t.Fatalf("write stale process identity: %v", err)
	}
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(managementDirectory, true)).CombinedOutput()
	if err == nil {
		t.Fatalf("termination command output = %q, want identity failure", result)
	}
	if !strings.Contains(string(result), "ssh_cancel_cleanup_identity_mismatch") {
		t.Fatalf("termination command output = %q, want identity mismatch", result)
	}
	if err := command.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("stale identity caused the unrelated process to be signaled: %v", err)
	}
}

func TestTerminationCommandKeepsDescendantsAliveWhenRequested(t *testing.T) {
	command := exec.CommandContext(t.Context(), "bash", "-c", `tail -f /dev/null & printf '%s\n' "$!"; wait`)
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	childPIDStream, pipeErr := command.StdoutPipe()
	if pipeErr != nil {
		t.Fatalf("open descendant PID stream: %v", pipeErr)
	}
	if startErr := command.Start(); startErr != nil {
		t.Fatalf("start wrapper and descendant: %v", startErr)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})
	childPIDText, err := bufio.NewReader(childPIDStream).ReadString('\n')
	if err != nil {
		t.Fatalf("receive descendant PID: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(childPIDText))
	if err != nil {
		t.Fatalf("parse descendant PID: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(childPID, syscall.SIGKILL)
	})

	managementDirectory := t.TempDir()
	writeManagedProcessIdentity(t, managementDirectory, command.Process.Pid)
	result, err := exec.CommandContext(t.Context(), "bash", "-c", renderTerminationCommand(managementDirectory, true)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if err := syscall.Kill(childPID, 0); err != nil {
		t.Fatalf("descendant did not survive wrapper-only cancellation: %v", err)
	}
}

func writeManagedProcessIdentity(t *testing.T, managementDirectory string, pid int) {
	t.Helper()
	identity, err := exec.CommandContext(t.Context(), "bash", "-c", `
pid=$1
session=$(ps -o sess= -p "$pid" | tr -d ' ')
if [ -r "/proc/$pid/stat" ]; then
	stat=$(cat "/proc/$pid/stat")
	stat=${stat##*) }
	set -- $stat
	started="proc:${20}"
else
	started="ps:$(ps -o lstart= -p "$pid")"
fi
printf '%s|%s|%s\n' "$pid" "$session" "$started"
`, "bash", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatalf("read process identity: %v", err)
	}
	if err := os.WriteFile(filepath.Join(managementDirectory, "cmd.pid"), []byte(strconv.Itoa(pid)), 0o600); err != nil {
		t.Fatalf("write PID file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(managementDirectory, processIdentityFileName), identity, 0o600); err != nil {
		t.Fatalf("write process identity: %v", err)
	}
}

func TestVersionedBashCleansUpCancellationDuringRetryBackoff(t *testing.T) {
	module := cancellationWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var attemptedHandle string
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args bashActivityArgs) (*bashActivityResult, error) {
			attemptedHandle = args.ExecutionHandle
			return nil, errors.New("retryable failure after launching command")
		},
		activity.RegisterOptions{Name: "ssh/bash"},
	)
	var cleanupArgs cancelBashActivityArgs
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args cancelBashActivityArgs) (*cancelBashActivityResult, error) {
			cleanupArgs = args
			return &cancelBashActivityResult{Outcome: cancellationCleanupOutcomeTerminated}, nil
		},
		activity.RegisterOptions{Name: "ssh/" + cancellationCleanupActivityName},
	)
	environment.RegisterDelayedCallback(environment.CancelWorkflow, time.Second)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		args := bashActivityArgs{Host: "host.example", Script: "true"}
		_, err := module.executeVersionedBash(ctx, executeCommandCancellationVersion, args, args)
		return err
	})

	if err := environment.GetWorkflowError(); err == nil || !temporal.IsCanceledError(err) {
		t.Fatalf("workflow error = %v, want cancellation", err)
	}
	if attemptedHandle == "" || cleanupArgs.ExecutionHandle != attemptedHandle {
		t.Fatalf("attempt handle = %q, cleanup handle = %q, want same non-empty handle", attemptedHandle, cleanupArgs.ExecutionHandle)
	}
}

func TestVersionedBashWaitsForActiveAttemptCleanup(t *testing.T) {
	module := cancellationWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var attemptedHandle string
	environment.RegisterActivityWithOptions(
		func(ctx context.Context, args bashActivityArgs) (*bashActivityResult, error) {
			attemptedHandle = args.ExecutionHandle
			<-ctx.Done()
			return nil, ctx.Err()
		},
		activity.RegisterOptions{Name: "ssh/bash"},
	)
	cleanupCompleted := false
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args cancelBashActivityArgs) (*cancelBashActivityResult, error) {
			if args.ExecutionHandle != attemptedHandle {
				return nil, errors.New("cleanup used a different execution handle")
			}
			cleanupCompleted = true
			return &cancelBashActivityResult{Outcome: cancellationCleanupOutcomeTerminated}, nil
		},
		activity.RegisterOptions{Name: "ssh/" + cancellationCleanupActivityName},
	)
	environment.RegisterDelayedCallback(environment.CancelWorkflow, time.Second)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		args := bashActivityArgs{Host: "host.example", Script: "true"}
		_, err := module.executeVersionedBash(ctx, starlarkBashCancellationVersion, args, args)
		return err
	})

	if err := environment.GetWorkflowError(); err == nil || !temporal.IsCanceledError(err) {
		t.Fatalf("workflow error = %v, want cancellation", err)
	}
	if !cleanupCompleted {
		t.Fatal("workflow cancellation completed before remote cleanup")
	}
}

func TestVersionedBashSurfacesCleanupFailure(t *testing.T) {
	module := cancellationWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	environment.RegisterActivityWithOptions(
		func(ctx context.Context, _ bashActivityArgs) (*bashActivityResult, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
		activity.RegisterOptions{Name: "ssh/bash"},
	)
	environment.RegisterActivityWithOptions(
		func(context.Context, cancelBashActivityArgs) (*cancelBashActivityResult, error) {
			return nil, temporal.NewNonRetryableApplicationError("cleanup failed", nonretryableErrorTypeSSHCleanupFailed, nil)
		},
		activity.RegisterOptions{Name: "ssh/" + cancellationCleanupActivityName},
	)
	environment.RegisterDelayedCallback(environment.CancelWorkflow, time.Second)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		args := bashActivityArgs{Host: "host.example", Script: "true"}
		_, err := module.executeVersionedBash(ctx, executeCommandCancellationVersion, args, args)
		return err
	})

	err := environment.GetWorkflowError()
	var applicationError *temporal.ApplicationError
	if !errors.As(err, &applicationError) || applicationError.Type() != nonretryableErrorTypeSSHCleanupFailed {
		t.Fatalf("workflow error = %v, want %s", err, nonretryableErrorTypeSSHCleanupFailed)
	}
	var details cancellationCleanupFailureDetails
	if detailsErr := applicationError.Details(&details); detailsErr != nil {
		t.Fatalf("decode cleanup failure details: %v", detailsErr)
	}
	if details.ExecutionHandle == "" || !details.CancellationRequested {
		t.Fatalf("cleanup failure details = %#v, want handle and cancellation provenance", details)
	}
}

func TestVersionedBashDefaultVersionPreservesLegacyActivityInput(t *testing.T) {
	module := cancellationWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	environment.OnGetVersion(executeCommandCancellationVersion, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	var captured bashActivityArgs
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args bashActivityArgs) (*bashActivityResult, error) {
			captured = args
			return &bashActivityResult{}, nil
		},
		activity.RegisterOptions{Name: "ssh/bash"},
	)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		legacyArgs := bashActivityArgs{Host: "legacy.example", Script: "true"}
		currentArgs := legacyArgs
		currentArgs.KeepDescendantsAlive = true
		_, err := module.executeVersionedBash(ctx, executeCommandCancellationVersion, legacyArgs, currentArgs)
		return err
	})

	if err := environment.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if captured.ExecutionHandle != "" || captured.KeepDescendantsAlive {
		t.Fatalf("legacy activity input = %#v, want omitted handle and prior descendant policy", captured)
	}
}

func TestVersionedBashUsesUniqueStableHandlesPerInvocation(t *testing.T) {
	module := cancellationWorkflowTestModule()
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var handles []string
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args bashActivityArgs) (*bashActivityResult, error) {
			handles = append(handles, args.ExecutionHandle)
			return &bashActivityResult{}, nil
		},
		activity.RegisterOptions{Name: "ssh/bash"},
	)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		for range 2 {
			args := bashActivityArgs{Host: "host.example", Script: "true"}
			if _, err := module.executeVersionedBash(ctx, starlarkBashCancellationVersion, args, args); err != nil {
				return err
			}
		}
		return nil
	})

	if err := environment.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error = %v", err)
	}
	if len(handles) != 2 || handles[0] == "" || handles[1] == "" || handles[0] == handles[1] {
		t.Fatalf("execution handles = %#v, want two unique non-empty handles", handles)
	}
}

func TestExecuteCommandUsesCancellationHandleAndDescendantPolicy(t *testing.T) {
	module := cancellationWorkflowTestModule()
	module.featureFlags = featureflags.NewMockFeatureFlags(nil)
	environment := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var captured bashActivityArgs
	environment.RegisterActivityWithOptions(
		func(_ context.Context, args bashActivityArgs) (*bashActivityResult, error) {
			captured = args
			return &bashActivityResult{}, nil
		},
		activity.RegisterOptions{Name: "ssh/bash"},
	)
	environment.ExecuteWorkflow(func(ctx workflow.Context) error {
		_, err := module.ExecuteCommand(ctx, command.ExecuteCommandArgs{
			Command:                 "true",
			Hostname:                "host.example",
			KeepDescendantsAlive:    true,
			CancellationGracePeriod: 45 * time.Second,
		})
		return err
	})

	if err := environment.GetWorkflowError(); err != nil {
		t.Fatalf("ExecuteCommand() error = %v", err)
	}
	if captured.ExecutionHandle == "" || !captured.KeepDescendantsAlive || captured.CancellationGracePeriod != 45*time.Second {
		t.Fatalf("ExecuteCommand() activity input = %#v, want cancellation handle and descendant policy", captured)
	}
}

func TestRenderTerminationCommandUsesRequestedGracePeriod(t *testing.T) {
	command := renderTerminationCommandWithGrace("/tmp/execution", false, 12*time.Second)
	if !strings.Contains(command, `while [ "$attempt" -lt 120 ]; do`) {
		t.Fatalf("termination command does not use requested grace period:\n%s", command)
	}
}

func TestCancellationCleanupActivityOptionsUseRequestedGracePeriod(t *testing.T) {
	gracePeriod := 3 * time.Minute
	var activityOptions workflow.ActivityOptions
	for _, option := range cancellationCleanupActivityOptions(gracePeriod) {
		option(&activityOptions)
	}
	wantStartToClose := gracePeriod + cancellationCleanupExecutionMargin
	wantScheduleToClose := wantStartToClose + cancellationCleanupRetryMargin
	if activityOptions.StartToCloseTimeout != wantStartToClose || activityOptions.ScheduleToCloseTimeout != wantScheduleToClose {
		t.Fatalf("cleanup timeouts = (%v, %v), want (%v, %v)", activityOptions.StartToCloseTimeout, activityOptions.ScheduleToCloseTimeout, wantStartToClose, wantScheduleToClose)
	}
	if options := cancellationCleanupActivityOptions(0); len(options) != 0 {
		t.Fatalf("default cleanup options = %#v, want registration defaults", options)
	}
}

func TestBashManagementDirectoryRejectsUntrustedHandle(t *testing.T) {
	if _, err := bashManagementDirectory("/var/lib/maestro", "run", "activity", "../other"); err == nil {
		t.Fatal("bashManagementDirectory() accepted a path-like execution handle")
	}
}

func TestNewModuleRegistersCancellationCleanupActivity(t *testing.T) {
	recordingWorker := workertest.NewRecordingWorker()
	if _, err := NewModule(
		&ModuleConfig{User: "test", AllowInsecureHostKey: true},
		recordingWorker,
		nil,
		featureflags.NewMockFeatureFlags(nil),
		"test-datacenter",
	); err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	if _, ok := recordingWorker.Activities["ssh/"+cancellationCleanupActivityName]; !ok {
		t.Fatalf("registered activities = %#v, want ssh/%s", recordingWorker.Activities, cancellationCleanupActivityName)
	}
}

func cancellationWorkflowTestModule() *Module {
	timeout := temporalutil.Timeout{StartToClose: time.Minute, ScheduleToClose: time.Hour}
	return &Module{
		bashFn: temporalutil.NewExecuteActivityFunc(
			"ssh", "bash", func(context.Context, bashActivityArgs) (*bashActivityResult, error) { return nil, nil }, timeout,
		),
		cancelBashFn: temporalutil.NewExecuteActivityFunc(
			"ssh", cancellationCleanupActivityName, func(context.Context, cancelBashActivityArgs) (*cancelBashActivityResult, error) { return nil, nil }, timeout,
		),
	}
}
