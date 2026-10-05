// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package ssh: test that setsid/nohup order is equivalent for our use case.
// These tests run local shell commands (no Docker/SSH) to verify that both
// "setsid nohup" and "nohup setsid" produce the same behavior: the inner
// shell's $$ equals the process group ID, so kill -- -PGID terminates the tree.

package ssh

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// runOrderTest runs a launch command with the given prefix (e.g. "setsid nohup" or "nohup setsid"),
// waits for the pid file, returns the written PID and the actual PGID of that process.
// It kills the process group before returning so no stray processes remain.
func runOrderTest(t *testing.T, prefix, pidFile string) (writtenPID, actualPGID int) {
	t.Helper()
	pidFile = filepath.Clean(pidFile)
	dir := filepath.Dir(pidFile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Run: ( prefix sh -c 'echo $$ > pidFile; sleep 5' & ); wait for file; read pid; get pgid; kill group
	script := `( ` + prefix + ` sh -c 'echo $$ > "` + pidFile + `"; sleep 5' & ); ` +
		`for i in 1 2 3 4 5 6 7 8 9 10; do [ -s "` + pidFile + `" ] && break; sleep 0.2; done; ` +
		`pid=$(cat "` + pidFile + `" | tr -d '[:space:]'); ` +
		`pgid=$(ps -o pgid= -p "$pid" 2>/dev/null | tr -d ' '); ` +
		`echo "PID=$pid PGID=$pgid"; ` +
		`kill -- -"$pgid" 2>/dev/null; wait 2>/dev/null; true`
	cmd := exec.Command("bash", "-c", script)
	cmd.Stderr = nil
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("script failed: %s", out)
	}

	// Parse "PID=123 PGID=123"
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var last string
	for _, l := range lines {
		if strings.HasPrefix(l, "PID=") {
			last = l
		}
	}
	if last == "" {
		t.Fatalf("no PID= line in output: %s", out)
	}
	parts := strings.Fields(last)
	var pidStr, pgidStr string
	for _, p := range parts {
		if strings.HasPrefix(p, "PID=") {
			pidStr = strings.TrimPrefix(p, "PID=")
		}
		if strings.HasPrefix(p, "PGID=") {
			pgidStr = strings.TrimPrefix(p, "PGID=")
		}
	}
	if pidStr == "" {
		t.Fatalf("PID not found in %s", last)
	}
	if pgidStr == "" {
		t.Fatalf("PGID not found in %s", last)
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil {
		t.Fatal(err)
	}
	pgid, err := strconv.Atoi(pgidStr)
	if err != nil {
		t.Fatal(err)
	}
	return pid, pgid
}

// TestSetsidNohupVsNohupSetsid verifies that "setsid nohup" and "nohup setsid" are
// equivalent for our launch contract: the PID written by the inner shell (echo $$)
// must equal the process group ID so that kill -- -PGID terminates the whole tree.
func TestSetsidNohupVsNohupSetsid(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pidFileA := filepath.Join(dir, "setsid_nohup.pid")
	pidFileB := filepath.Join(dir, "nohup_setsid.pid")

	// Run "setsid nohup sh -c 'echo $$ > ...; sleep 5'"
	writtenA, pgidA := runOrderTest(t, "setsid nohup", pidFileA)
	// Run "nohup setsid sh -c 'echo $$ > ...; sleep 5'"
	writtenB, pgidB := runOrderTest(t, "nohup setsid", pidFileB)

	// In both cases, the written value must equal the PGID (so kill -- -PGID works).
	if writtenA != pgidA {
		t.Errorf("setsid nohup: written PID should equal PGID: got writtenPID=%d pgid=%d", writtenA, pgidA)
	}
	if writtenB != pgidB {
		t.Errorf("nohup setsid: written PID should equal PGID: got writtenPID=%d pgid=%d", writtenB, pgidB)
	}
}

// TestSetsidNohupKillGroup verifies that with "setsid nohup", kill -- -PGID
// actually terminates the process group (sanity check for timeout kill).
func TestSetsidNohupKillGroup(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "cmd.pid")

	// Start a long-running command in background; capture its PGID via pid file.
	start := exec.Command("bash", "-c",
		`( setsid nohup sh -c 'echo $$ > "`+pidFile+`"; sleep 60' & ); echo started`)
	start.Dir = dir
	if err := start.Run(); err != nil {
		t.Fatal(err)
	}

	// Wait for pid file
	for i := 0; i < 25; i++ {
		time.Sleep(200 * time.Millisecond)
		b, _ := os.ReadFile(pidFile)
		pidStr := strings.TrimSpace(string(b))
		if pidStr == "" {
			continue
		}
		pgid, err := strconv.Atoi(pidStr)
		if err != nil {
			t.Fatal(err)
		}

		// Verify process is running
		check := exec.Command("bash", "-c", "ps -o pgid= -p "+pidStr+" | tr -d ' '")
		checkOut, _ := check.Output()
		actualPGID := strings.TrimSpace(string(checkOut))
		if actualPGID == "" {
			continue // process not visible yet
		}
		if strconv.Itoa(pgid) != actualPGID {
			t.Fatalf("written value should be PGID: got %s, want %d", actualPGID, pgid)
		}

		// Kill the process group
		killCmd := exec.Command("kill", "--", "-"+pidStr)
		if err := killCmd.Run(); err != nil {
			t.Fatal(err)
		}

		// Process should disappear shortly
		time.Sleep(300 * time.Millisecond)
		check2 := exec.Command("bash", "-c", "ps -p "+pidStr+" >/dev/null 2>&1; echo $?")
		out2, _ := check2.Output()
		if string(out2) != "1\n" {
			t.Errorf("process should be gone after kill -- -PGID: got %q", string(out2))
		}
		return
	}
	t.Fatal("pid file never appeared or process never visible")
}
