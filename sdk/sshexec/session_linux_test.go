// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sshexec

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func blockSessionHelper() {
	wake := make(chan os.Signal, 1)
	signal.Notify(wake, syscall.SIGUSR2)
	for range wake {
	}
}

// This subprocess creates genuine session members without a shell test double.
func TestTerminationSessionHelper(t *testing.T) {
	mode := os.Getenv("SSH_SESSION_HELPER")
	if mode == "" {
		return
	}
	if mode == "leaf" {
		signal.Ignore(syscall.SIGTERM)
		fmt.Printf("child:%d\n", os.Getpid())
		blockSessionHelper()
	}
	if mode == "restore" || mode == "restore-hang" {
		signal.Ignore(syscall.SIGTERM)
		release := make(chan os.Signal, 1)
		signal.Notify(release, syscall.SIGUSR1)
		fmt.Printf("restore:%d\n", os.Getpid())
		<-release
		if err := os.WriteFile(os.Getenv("SSH_RESTORE_MARKER"), []byte(fmt.Sprintf("restored:%d", os.Getpid())), 0o600); err != nil {
			os.Exit(1)
		}
		if mode == "restore-hang" {
			blockSessionHelper()
		}
		os.Exit(0)
	}
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	child := exec.Command(os.Args[0], "-test.run=^TestTerminationSessionHelper$")
	if mode == "timeout" {
		child = exec.Command("timeout", "300s", os.Args[0], "-test.run=^TestTerminationSessionHelper$")
	} else {
		child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	child.Env = append(os.Environ(), "SSH_SESSION_HELPER=leaf")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	<-term
	if mode == "restore-parent" || mode == "spawn-parent" {
		restore := exec.Command(os.Args[0], "-test.run=^TestTerminationSessionHelper$")
		restore.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		restoreMode := "restore"
		if mode == "spawn-parent" {
			restoreMode = "restore-hang"
		}
		restore.Env = append(os.Environ(), "SSH_SESSION_HELPER="+restoreMode)
		restore.Stdout, restore.Stderr = os.Stdout, os.Stderr
		if err := restore.Run(); err != nil {
			os.Exit(1)
		}
	}
	if mode == "resist" {
		blockSessionHelper()
	}
	os.Exit(0)
}

func TestTerminationDrainsDedicatedSession(t *testing.T) {
	for _, mode := range []string{"exit", "resist", "timeout", "restore-parent", "spawn-parent", "retry", "retry-stale"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "timeout" {
				if _, err := exec.LookPath("timeout"); err != nil {
					t.Fatal("GNU timeout required for Linux regression")
				}
			}
			dir := t.TempDir()
			marker := filepath.Join(dir, "restored")
			command := exec.Command(os.Args[0], "-test.run=^TestTerminationSessionHelper$")
			command.Env = append(os.Environ(), "SSH_SESSION_HELPER="+mode, "SSH_RESTORE_MARKER="+marker)
			command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			stdout, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			command.Stderr = os.Stderr
			if startErr := command.Start(); startErr != nil {
				t.Fatal(startErr)
			}
			t.Cleanup(func() {
				// The test owns this newly created session, including any failed regression's children.
				_ = exec.Command("pkill", "-KILL", "-s", strconv.Itoa(command.Process.Pid)).Run()
				_ = command.Process.Kill()
				_ = command.Wait()
			})
			ready := make(chan int, 1)
			restoreReady := make(chan int, 1)
			go func() {
				defer close(ready)
				defer close(restoreReady)
				scanner := bufio.NewScanner(stdout)
				for scanner.Scan() {
					if strings.HasPrefix(scanner.Text(), "child:") {
						pid, _ := strconv.Atoi(strings.TrimPrefix(scanner.Text(), "child:"))
						ready <- pid
					}
					if strings.HasPrefix(scanner.Text(), "restore:") {
						pid, _ := strconv.Atoi(strings.TrimPrefix(scanner.Text(), "restore:"))
						restoreReady <- pid
					}
				}
			}()
			var child int
			select {
			case child = <-ready:
			case <-time.After(10 * time.Second):
				t.Fatal("child readiness deadline")
			}
			if child <= 0 {
				t.Fatal("helper did not start")
			}
			childGroup, err := syscall.Getpgid(child)
			if err != nil || childGroup == command.Process.Pid {
				t.Fatalf("helper did not create another group: %d %v", childGroup, err)
			}
			sentinel := exec.Command("tail", "-f", "/dev/null")
			sentinel.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if startErr := sentinel.Start(); startErr != nil {
				t.Fatal(startErr)
			}
			t.Cleanup(func() { _ = sentinel.Process.Kill(); _ = sentinel.Wait() })
			writeManagedProcessIdentity(t, dir, command.Process.Pid)
			if strings.HasPrefix(mode, "retry") {
				first := exec.Command("bash", "-c", TerminationCommand(dir, false, 30*time.Second))
				first.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
				if startErr := first.Start(); startErr != nil {
					t.Fatal(startErr)
				}
				t.Cleanup(func() { _ = syscall.Kill(-first.Process.Pid, syscall.SIGKILL); _ = first.Wait() })
				reaped := make(chan error, 1)
				go func() { reaped <- command.Wait() }()
				select {
				case waitErr := <-reaped:
					if waitErr != nil {
						t.Fatal(waitErr)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("launcher did not exit after TERM")
				}
				_ = syscall.Kill(-first.Process.Pid, syscall.SIGKILL)
				_ = first.Wait()
				if signalErr := syscall.Kill(child, 0); signalErr != nil {
					t.Fatalf("retry lost surviving helper: %v", signalErr)
				}
			}
			if mode == "retry-stale" {
				checkpoint := filepath.Join(dir, "cancel.session")
				saved, readErr := os.ReadFile(checkpoint)
				if readErr != nil {
					t.Fatal(readErr)
				}
				lines := strings.Split(strings.TrimSpace(string(saved)), "\n")
				for index := 1; index < len(lines); index++ {
					fields := strings.Split(lines[index], "|")
					if fields[0] == strconv.Itoa(child) {
						fields[2] = "proc:stale"
						lines[index] = strings.Join(fields, "|")
					}
				}
				if writeErr := os.WriteFile(checkpoint, []byte(strings.Join(lines, "\n")+"\n"), 0o600); writeErr != nil {
					t.Fatal(writeErr)
				}
				rejected, rejectErr := exec.Command("bash", "-c", TerminationCommand(dir, false, time.Second)).CombinedOutput()
				if rejectErr == nil || !strings.Contains(string(rejected), "identity_mismatch") {
					t.Fatalf("stale witness accepted: %v: %s", rejectErr, rejected)
				}
				if signalErr := syscall.Kill(child, 0); signalErr != nil {
					t.Fatalf("stale witness signaled helper: %v", signalErr)
				}
				if writeErr := os.WriteFile(checkpoint, saved, 0o600); writeErr != nil {
					t.Fatal(writeErr)
				}
			}
			// Process probes add scheduling overhead beyond the configured signal grace period.
			cleanupCtx, cancelCleanup := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancelCleanup()
			termination := exec.CommandContext(cleanupCtx, "bash", "-c", TerminationCommand(dir, false, time.Second))
			termination.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			termination.Cancel = func() error {
				return syscall.Kill(-termination.Process.Pid, syscall.SIGKILL)
			}
			termination.WaitDelay = time.Second
			type terminationResult struct {
				output []byte
				err    error
			}
			terminated := make(chan terminationResult, 1)
			go func() {
				output, runErr := termination.CombinedOutput()
				terminated <- terminationResult{output: output, err: runErr}
			}()
			if mode == "restore-parent" || mode == "spawn-parent" {
				select {
				case restorePID := <-restoreReady:
					if restorePID <= 1 {
						t.Fatal("restoration did not start")
					}
					if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
						t.Fatalf("restoration finished before release: %v", statErr)
					}
					if signalErr := syscall.Kill(restorePID, syscall.SIGUSR1); signalErr != nil {
						t.Fatal(signalErr)
					}
				case result := <-terminated:
					t.Fatalf("cleanup finished before restoration: %v: %s", result.err, result.output)
				case <-time.After(10 * time.Second):
					t.Fatal("restoration readiness deadline")
				}
			}
			result := <-terminated
			out, err := result.output, result.err
			if err != nil {
				t.Fatalf("termination: %v: %s", err, out)
			}
			if strings.TrimSpace(string(out)) != OutcomeKilled {
				t.Fatalf("resistant descendant was not escalated: %s", out)
			}
			state, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(child)).Output()
			if text := strings.TrimSpace(string(state)); text != "" && !strings.HasPrefix(text, "Z") {
				t.Fatalf("child survived cancellation: pid=%d state=%s", child, text)
			}
			if err := sentinel.Process.Signal(syscall.Signal(0)); err != nil {
				t.Fatalf("unrelated session changed: %v", err)
			}
			if mode == "restore-parent" || mode == "spawn-parent" {
				data, readErr := os.ReadFile(marker)
				if readErr != nil || !strings.HasPrefix(string(data), "restored:") {
					t.Fatalf("grace-period restoration was interrupted: %v", readErr)
				}
				restoredPID := strings.TrimPrefix(string(data), "restored:")
				restoredState, _ := exec.Command("ps", "-o", "stat=", "-p", restoredPID).Output()
				if text := strings.TrimSpace(string(restoredState)); text != "" && !strings.HasPrefix(text, "Z") {
					t.Fatalf("new cleanup group survived: %s", text)
				}
			}
		})
	}
}

func TestTerminationRejectsSharedSession(t *testing.T) {
	command := exec.Command("tail", "-f", "/dev/null")
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
	dir := t.TempDir()
	writeManagedProcessIdentity(t, dir, command.Process.Pid)
	out, err := exec.CommandContext(t.Context(), "bash", "-c", TerminationCommand(dir, false, time.Second)).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "ssh_cancel_cleanup_identity_mismatch") {
		t.Fatalf("shared session accepted: %v: %s", err, out)
	}
	if err := command.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("shared-session command was signaled: %v", err)
	}
}

func TestSessionCheckpointSnapshot(t *testing.T) {
	for _, mode := range []string{"regular", "symlink", "swap-after-check", "swap-between-reads", "swap-after-open", "stat-failure"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			checkpoint := filepath.Join(dir, "cancel.session")
			original := "700|700|proc:leader\n701|701|proc:member\n"
			replacement := "700|700|proc:leader\n702|702|proc:member\n"
			if err := os.WriteFile(checkpoint, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "replacement"), []byte(replacement), 0o600); err != nil {
				t.Fatal(err)
			}
			if mode == "symlink" {
				if err := os.Remove(checkpoint); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(dir, "replacement"), checkpoint); err != nil {
					t.Fatal(err)
				}
			}
			// Replace the path immediately after validation or the first read, without scheduling races.
			script := `management_directory=$1
mode=$2
` + sessionTerminationScript + `
identity_pid=700
expected_session=700
expected_started=proc:leader
read_session_member() { printf '%s|%s|proc:member\n' "$1" "$1"; }
[() {
    command [ "$@"
    result=$?
    case "$mode:$*:$result" in
      "swap-after-check:! -L $session_checkpoint ]:0")
        mv "$session_checkpoint" "$management_directory/original"
        ln -s "$management_directory/replacement" "$session_checkpoint"
        ;;
    esac
    return "$result"
}
sed() {
    command sed "$@" || return
    if [ "$mode" = swap-between-reads ] && [ "$*" = "-n 1p $session_checkpoint" ]; then
        mv "$management_directory/replacement" "$session_checkpoint"
    fi
}
cat() {
    if [ "$mode" = swap-after-open ]; then
        mv "$session_checkpoint" "$management_directory/original"
        ln -s "$management_directory/replacement" "$session_checkpoint"
    fi
    command cat "$@"
}
stat() {
    [ "$mode" != stat-failure ] || return 1
    command stat "$@"
}
restore_session_checkpoint || exit 2
printf '%s\n' "$session_members"
`
			out, err := exec.CommandContext(t.Context(), "bash", "-c", script, "checkpoint-test", dir, mode).CombinedOutput()
			if mode == "symlink" || mode == "swap-after-check" || mode == "stat-failure" {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
					t.Fatalf("unverified checkpoint accepted: err=%v output=%s", err, out)
				}
				if data, readErr := os.ReadFile(filepath.Join(dir, "replacement")); readErr != nil || string(data) != replacement {
					t.Fatalf("symlink target changed: %v: %s", readErr, data)
				}
				return
			}
			if err != nil || string(out) != "701|701|proc:member\n" {
				t.Fatalf("checkpoint snapshot changed: err=%v output=%s", err, out)
			}
		})
	}
}
