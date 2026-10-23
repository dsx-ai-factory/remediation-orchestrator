// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package sshexec

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTerminationCommandUsesRequestedGracePeriod(t *testing.T) {
	command := TerminationCommand("/tmp/execution", false, 12*time.Second)
	if !strings.Contains(command, `while [ "$attempt" -lt 120 ]; do`) {
		t.Fatalf("termination command does not use requested grace period:\n%s", command)
	}
}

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
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(managementDirectory, true, 0)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != OutcomeTerminated {
		t.Fatalf("termination outcome = %q, want %q", got, OutcomeTerminated)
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
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(managementDirectory, true, 0)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != OutcomeKilled {
		t.Fatalf("termination outcome = %q, want %q", got, OutcomeKilled)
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
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(managementDirectory, false, 0)).CombinedOutput()
	if err != nil {
		t.Fatalf("process-group termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != OutcomeTerminated {
		t.Fatalf("process-group termination outcome = %q, want %q", got, OutcomeTerminated)
	}
}

func TestTerminationCommandTreatsMissingDirectoryAsNoProcess(t *testing.T) {
	managementDirectory := filepath.Join(t.TempDir(), "not-created")
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(managementDirectory, false, 0)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got != OutcomeNoProcess {
		t.Fatalf("termination outcome = %q, want %q", got, OutcomeNoProcess)
	}
	if _, err := os.Stat(filepath.Join(managementDirectory, cancellationRequestedFileName)); err != nil {
		t.Fatalf("cancellation tombstone was not persisted before reporting no process: %v", err)
	}
}

func TestTerminationCommandFailsWhenLaunchedProcessHasNoPID(t *testing.T) {
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(t.TempDir(), false, 0)).CombinedOutput()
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
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(managementDirectory, false, 0)).CombinedOutput()
	if err != nil {
		t.Fatalf("termination command: %v: %s", err, result)
	}
	if got := strings.TrimSpace(string(result)); got == OutcomeAlreadyCompleted {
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
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(managementDirectory, true, 0)).CombinedOutput()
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

func TestTerminationCommandHandlesExitDuringIdentityRead(t *testing.T) {
	for _, keepDescendants := range []bool{false, true} {
		for _, exits := range []bool{false, true} {
			t.Run(strconv.FormatBool(keepDescendants)+"/exits="+strconv.FormatBool(exits), func(t *testing.T) {
				dir := t.TempDir()
				const pid = "2147483647"
				if err := os.WriteFile(filepath.Join(dir, pidFileName), []byte(pid+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, processIdentityFileName), []byte(pid+"|"+pid+"|ps:started\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				bin := t.TempDir()
				// Make the process disappear between the liveness and identity probes.
				ps := `#!/bin/sh
case "$*" in
  '-eo pgid=,sess=,stat=')
    [ -f "$SSH_TEST_EXITED" ] || printf '2147483647 2147483647 S\n'
    ;;
  '-p 2147483647') test ! -f "$SSH_TEST_EXITED" ;;
  '-o stat= -p 2147483647')
    [ ! -f "$SSH_TEST_EXITED" ] || exit 1
    printf 'S\n'
    ;;
  '-o sess= -p 2147483647')
    if [ "$SSH_TEST_EXIT" = true ]; then
      : > "$SSH_TEST_EXITED"
      exit 1
    fi
    printf 'different-session\n'
    ;;
  '-o lstart= -p 2147483647')
    [ ! -f "$SSH_TEST_EXITED" ] || exit 1
    printf 'started\n'
    ;;
  *) exit 2 ;;
esac
`
				if err := os.WriteFile(filepath.Join(bin, "ps"), []byte(ps), 0o700); err != nil {
					t.Fatal(err)
				}
				cmd := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(dir, keepDescendants, 0))
				cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "SSH_TEST_EXITED="+filepath.Join(dir, "exited"), "SSH_TEST_EXIT="+strconv.FormatBool(exits))
				result, err := cmd.CombinedOutput()
				if exits {
					if err != nil || strings.TrimSpace(string(result)) != OutcomeAlreadyStopped {
						t.Fatalf("vanished process outcome = %q, error = %v", result, err)
					}
				} else if err == nil || !strings.Contains(string(result), "ssh_cancel_cleanup_identity_mismatch") {
					t.Fatalf("live process with changed identity outcome = %q, error = %v", result, err)
				}
			})
		}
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
	result, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(managementDirectory, true, 0)).CombinedOutput()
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

func TestManagementDirectoryRejectsUntrustedHandle(t *testing.T) {
	if _, err := ManagementDirectory("/var/lib/maestro", "run", "activity", "../other"); err == nil {
		t.Fatal("ManagementDirectory() accepted a path-like execution handle")
	}
}

// TestNodeFileNamesMatchTemplates pins the literal file names in the launch
// template and the termination script to the constants Paths and
// TerminationCommand build from, so a drift on either side cannot silently
// break artifact paths or the cleanup.
func TestNodeFileNamesMatchTemplates(t *testing.T) {
	const dir = "/tmp/pin-check"
	paths := Paths(dir)
	var rendered strings.Builder
	if err := writeLaunchCommand(&rendered, bashTemplateData{
		ManagementDirectory: dir,
		GroupName:           "pin-group",
		Command:             "true",
		ExitCode:            map[string]int{},
	}); err != nil {
		t.Fatalf("launch template execution failed: %v", err)
	}
	launch := rendered.String()
	for name, path := range map[string]string{
		"stdout":    paths.StdoutPath,
		"stderr":    paths.StderrPath,
		"exit code": paths.ExitCodePath,
		"pid":       dir + "/" + pidFileName,
	} {
		if !strings.Contains(launch, path) {
			t.Errorf("launch template does not reference the %s file %q", name, path)
		}
	}
	termination := TerminationCommand(dir, false, 0)
	for name, fileName := range map[string]string{
		"pid":       pidFileName,
		"identity":  processIdentityFileName,
		"exit code": exitCodeFileName,
		"tombstone": cancellationRequestedFileName,
	} {
		if !strings.Contains(termination, "/"+fileName+`"`) {
			t.Errorf("termination script does not reference the %s file %q", name, fileName)
		}
	}
}

func TestExecutorRequiresClientAndLogger(t *testing.T) {
	config := Config{ManagementDirectory: "/tmp/validate", GroupName: "g", Command: "true"}
	if _, err := (&Executor{}).ExecuteIdempotently(t.Context(), config); !errors.Is(err, ErrInvalidConfiguration) {
		t.Errorf("ExecuteIdempotently() error = %v, want invalid configuration", err)
	}
	if _, err := (&Executor{}).ExecuteDirectly(t.Context(), "true"); !errors.Is(err, ErrInvalidConfiguration) {
		t.Errorf("ExecuteDirectly() error = %v, want invalid configuration", err)
	}
}

func TestKillCommandQuotesTheManagementDirectory(t *testing.T) {
	kill := KillCommand("/tmp/it's a dir", false)
	if !strings.Contains(kill, `'/tmp/it'\''s a dir'/`+pidFileName) {
		t.Errorf("KillCommand() = %q, want the directory shell-quoted", kill)
	}
	if !strings.Contains(kill, `kill -- -"$(cat "$pid_file")"`) {
		t.Errorf("KillCommand() = %q, want the whole process group signalled", kill)
	}
	leaderOnly := KillCommand("/tmp/run", true)
	if strings.Contains(leaderOnly, `-"$(cat`) {
		t.Errorf("KillCommand(keepDescendantsAlive) = %q, want only the leader signalled", leaderOnly)
	}
}

func TestIsCleanupOutcome(t *testing.T) {
	for _, outcome := range []string{OutcomeNoProcess, OutcomeAlreadyCompleted, OutcomeAlreadyStopped, OutcomeTerminated, OutcomeKilled} {
		if !IsCleanupOutcome(outcome) {
			t.Errorf("IsCleanupOutcome(%q) = false, want true", outcome)
		}
	}
	for _, outcome := range []string{"", "ssh_cancel_cleanup_identity_mismatch", "terminated\n"} {
		if IsCleanupOutcome(outcome) {
			t.Errorf("IsCleanupOutcome(%q) = true, want false", outcome)
		}
	}
}
