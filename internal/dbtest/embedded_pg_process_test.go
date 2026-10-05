// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

/*
embedded_pg_process_test contains manual probe tests used to understand how
embedded Postgres behaves with respect to process creation and re-parenting,
so we can choose an appropriate Bazel cpu:N tag for tests that start it.

Background:
  - Postgres spawns several helper processes (checkpointer, bgwriter, walwriter,
    logical replication launcher, client backends). These often re-parent, so
    counting only the OS subtree under the test process underestimates activity.
  - To get an accurate picture, we log both the OS subtree size and the server-side
    view (pg_stat_activity) plus the postmaster PID from postmaster.pid.
*/
package dbtest

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestEmbeddedPG_ProcessTree validates that starting embedded Postgres spawns
// additional processes beyond the test process itself. This helps calibrate
// Bazel cpu:N tagging by showing how much extra process activity occurs.
func TestEmbeddedPG_ProcessTree(t *testing.T) {
	pg := newTestPostgresEmpty(t)
	defer pg.Close()

	count, details, err := countProcessSubtree(os.Getpid())
	if err != nil {
		t.Fatalf("failed to inspect process tree: %v", err)
	}

	t.Logf("process subtree size (including test): %d", count)
	// Show a condensed view in logs to assist with cpu:N calibration.
	t.Logf("process subtree details:\n%s", details)

	if count <= 1 {
		t.Fatalf("expected > 1 processes in subtree after starting embedded postgres; got %d", count)
	}
}

// countProcessSubtree returns the number of processes in the subtree rooted at rootPID,
// along with a textual listing of PID, PPID and command for those processes.
func countProcessSubtree(rootPID int) (int, string, error) {
	cmd := exec.Command("ps", "-e", "-o", "pid=", "-o", "ppid=", "-o", "comm=")
	out, err := cmd.Output()
	if err != nil {
		return 0, "", fmt.Errorf("ps failed: %w", err)
	}

	type proc struct {
		pid  int
		ppid int
		comm string
	}

	// Parse output lines: "<pid> <ppid> <comm>"
	scanner := bufio.NewScanner(strings.NewReader(string(out)))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	childrenByParent := make(map[int][]int)
	infoByPid := make(map[int]proc)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		pidVal, err1 := strconv.Atoi(fields[0])
		ppidVal, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		comm := strings.Join(fields[2:], " ")
		infoByPid[pidVal] = proc{pid: pidVal, ppid: ppidVal, comm: comm}
		childrenByParent[ppidVal] = append(childrenByParent[ppidVal], pidVal)
	}
	if err := scanner.Err(); err != nil {
		return 0, "", fmt.Errorf("failed to parse ps output: %w", err)
	}

	// BFS from rootPID to collect subtree
	queue := []int{rootPID}
	visited := make(map[int]bool)
	var order []proc

	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if visited[pid] {
			continue
		}
		visited[pid] = true
		if p, ok := infoByPid[pid]; ok {
			order = append(order, p)
		}
		for _, child := range childrenByParent[pid] {
			if !visited[child] {
				queue = append(queue, child)
			}
		}
	}

	// Build details output sorted in discovery order
	var b strings.Builder
	for _, p := range order {
		fmt.Fprintf(&b, "PID=%d PPID=%d COMM=%s\n", p.pid, p.ppid, p.comm)
	}

	return len(order), b.String(), nil
}

// TestEmbeddedPG_ServerProcessEnumeration enumerates Postgres server processes via
// server introspection so it remains accurate even if the OS-level parent of
// the server processes is not the test process (e.g., daemonized/re-parented).
func TestEmbeddedPG_ServerProcessEnumeration(t *testing.T) {
	pg := newTestPostgresEmpty(t)
	defer pg.Close()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, pg.ConnectionURL)
	if err != nil {
		t.Fatalf("failed to connect to postgres: %v", err)
	}
	defer conn.Close(ctx)

	// Get data directory to locate postmaster.pid
	var dataDir string
	if err = conn.QueryRow(ctx, "SHOW data_directory").Scan(&dataDir); err != nil {
		t.Fatalf("failed to get data_directory: %v", err)
	}

	// Read postmaster PID directly
	postmasterPid, pidReadErr := readPostmasterPID(dataDir)
	if pidReadErr == nil {
		t.Logf("postmaster.pid PID: %d (data_directory=%s)", postmasterPid, dataDir)
	} else {
		t.Logf("warning: could not read postmaster.pid: %v", pidReadErr)
	}

	// Enumerate server processes via pg_stat_activity
	rows, err := conn.Query(ctx, `
        SELECT pid, coalesce(backend_type, ''), coalesce(state, '')
        FROM pg_stat_activity
        ORDER BY pid
    `)
	if err != nil {
		t.Fatalf("failed to query pg_stat_activity: %v", err)
	}
	defer rows.Close()

	type sproc struct {
		pid   int
		btype string
		state string
	}
	var procs []sproc
	for rows.Next() {
		var p sproc
		if err := rows.Scan(&p.pid, &p.btype, &p.state); err != nil {
			t.Fatalf("scan: %v", err)
		}
		procs = append(procs, p)
	}
	if rows.Err() != nil {
		t.Fatalf("rows: %v", rows.Err())
	}

	t.Logf("pg_stat_activity count: %d", len(procs))
	var b strings.Builder
	for _, p := range procs {
		fmt.Fprintf(&b, "PID=%d TYPE=%s STATE=%s\n", p.pid, p.btype, p.state)
	}
	t.Logf("pg_stat_activity details:\n%s", b.String())

	if len(procs) == 0 {
		t.Fatalf("expected at least one server process in pg_stat_activity")
	}

	// Also compute OS subtree size to contrast with server-side enumeration
	subtreeCount, _, countErr := countProcessSubtree(os.Getpid())
	if countErr != nil {
		t.Logf("warning: failed to compute process subtree: %v", countErr)
	}

	t.Logf("Summary: embedded Postgres re-parents; OS subtree shows ~%d, server shows %d backends.", subtreeCount, len(procs))
}

func readPostmasterPID(dataDir string) (int, error) {
	f, err := os.Open(filepath.Join(dataDir, "postmaster.pid"))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	rd := bufio.NewReader(f)
	line, err := rd.ReadString('\n')
	if err != nil && err != io.EOF {
		return 0, err
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return 0, fmt.Errorf("empty postmaster.pid")
	}
	pid, err := strconv.Atoi(line)
	if err != nil {
		return 0, err
	}
	return pid, nil
}
