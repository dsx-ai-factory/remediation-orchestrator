// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/postgresready"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestRunReportsSanitizedFailure(t *testing.T) {
	t.Setenv("MAESTRO_DB_CONNECTION_STRING", "postgres://user:private-password@%invalid/db")
	var stderr bytes.Buffer
	if code := run(t.Context(), nil, io.Discard, &stderr); code != 1 {
		t.Fatalf("exit status = %d, want 1", code)
	}
	const want = "invalid PostgreSQL readiness connection configuration\n"
	if got := stderr.String(); got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}

func TestRunHelpWithoutConnectionString(t *testing.T) {
	t.Setenv("MAESTRO_DB_CONNECTION_STRING", "")
	for _, helpFlag := range []string{"-h", "--help"} {
		t.Run(helpFlag, func(t *testing.T) {
			var stderr bytes.Buffer
			if code := run(t.Context(), []string{helpFlag, "postgres://user:private-password@localhost/db"}, io.Discard, &stderr); code != 0 {
				t.Fatalf("exit status = %d, stderr = %q, want 0", code, stderr.String())
			}
			message := stderr.String()
			for _, want := range []string{
				"Usage: database-ready", "positive integer (default 10)", "--wait-seconds", "--interval-seconds",
				"MAESTRO_DB_CONNECTION_STRING", "READINESS_SECRET_NAMESPACE", "READINESS_SECRET_NAME", "READINESS_SECRET_KEY",
			} {
				if !strings.Contains(message, want) {
					t.Fatalf("stderr = %q, want help containing %q", message, want)
				}
			}
			if strings.Contains(message, "private-password") {
				t.Fatalf("stderr = %q, want help without arguments", message)
			}
		})
	}
}

func TestRunAcceptsRuntimeOptionsWithoutMigrating(t *testing.T) {
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	t.Setenv("MAESTRO_DB_CONNECTION_STRING", pool.Config().ConnString()+"?statement_timeout=60000")
	for _, tc := range []struct {
		args   []string
		stdout string
	}{
		{args: []string{"--timeout-seconds", "5"}},
		{args: []string{"--wait-seconds", "5", "--interval-seconds", "1", "--timeout-seconds", "5"}, stdout: "PostgreSQL authenticated SELECT 1 ready\n"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), tc.args, &stdout, &stderr); code != 0 {
			t.Fatalf("exit status = %d, stderr = %q", code, stderr.String())
		}
		if stdout.String() != tc.stdout || stderr.Len() != 0 {
			t.Fatalf("stdout = %q, stderr = %q, want stdout %q", stdout.String(), stderr.String(), tc.stdout)
		}
	}
	var versionTable *string
	if err := pool.QueryRow(t.Context(), "SELECT to_regclass('public.db_version')::text").Scan(&versionTable); err != nil {
		t.Fatal(err)
	}
	if versionTable != nil {
		t.Fatalf("readiness created migration table %q", *versionTable)
	}
}

func TestParseOptions(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want postgresready.Options
	}{
		{name: "one shot defaults", want: postgresready.Options{Timeout: 10 * time.Second}},
		{name: "one shot timeout", args: []string{"--timeout-seconds", "7"}, want: postgresready.Options{Timeout: 7 * time.Second}},
		{name: "wait defaults", args: []string{"--wait-seconds", "300"}, want: postgresready.Options{Timeout: 10 * time.Second, Wait: 300 * time.Second, Interval: 3 * time.Second}},
		{name: "wait explicit", args: []string{"--wait-seconds", "30", "--interval-seconds", "2", "--timeout-seconds", "5"}, want: postgresready.Options{Timeout: 5 * time.Second, Wait: 30 * time.Second, Interval: 2 * time.Second}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseOptions(tc.args)
			if err != nil || got != tc.want {
				t.Fatalf("options = %+v, error = %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestRunRejectsInvalidArgumentsWithoutSecrets(t *testing.T) {
	t.Setenv("MAESTRO_DB_CONNECTION_STRING", "postgres://user:private-password@db/x")
	for _, args := range [][]string{
		{"postgres://user:private-password@db/x"},
		{"--unknown=private-password"},
		{"--timeout-seconds=private-password"},
		{"--timeout-seconds=0"},
		{"--timeout-seconds=-1"},
		{"--timeout-seconds=9223372036854775807"},
		{"--wait-seconds=private-password"},
		{"--wait-seconds=0"},
		{"--wait-seconds=-1"},
		{"--wait-seconds=9223372036854775807"},
		{"--interval-seconds=3"},
		{"--wait-seconds=3", "--interval-seconds=0"},
		{"--wait-seconds=3", "--interval-seconds=-1"},
		{"--wait-seconds=3", "--interval-seconds=private-password"},
		{"--wait-seconds=3", "--interval-seconds=9223372036854775807"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), args, &stdout, &stderr); code != 1 || stdout.Len() != 0 || stderr.Len() == 0 || strings.Contains(stderr.String(), "private-password") {
			t.Fatalf("arguments %q: code = %d, stdout = %q, stderr = %q; want sanitized input failure", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestWaitRejectsInvalidConfigurationWithoutDelay(t *testing.T) {
	t.Setenv("READINESS_SECRET_NAMESPACE", "test-ns")
	t.Setenv("READINESS_SECRET_NAME", "database")
	t.Setenv("READINESS_SECRET_KEY", "uri")
	for _, tc := range []struct {
		name, dsn, want string
	}{
		{name: "missing", want: "PostgreSQL readiness requires MAESTRO_DB_CONNECTION_STRING; check Secret test-ns/database key uri\n"},
		{name: "malformed", dsn: "postgres://user:private-password@%invalid/db", want: "invalid PostgreSQL readiness connection configuration; check Secret test-ns/database key uri\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MAESTRO_DB_CONNECTION_STRING", tc.dsn)
			synctest.Test(t, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				started := time.Now()
				code := run(t.Context(), []string{"--wait-seconds", "300"}, &stdout, &stderr)
				if code != 1 || time.Since(started) != 0 || stdout.Len() != 0 || stderr.String() != tc.want {
					t.Fatalf("code = %d, elapsed = %v, stdout = %q, stderr = %q; want immediate sanitized configuration failure", code, time.Since(started), stdout.String(), stderr.String())
				}
			})
		})
	}
}

func TestMainCancelsProbeOnSignal(t *testing.T) {
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { listener.Close() })
			deadline := time.Now().Add(10 * time.Second)
			if err = listener.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			t.Setenv("MAESTRO_DB_CONNECTION_STRING", "postgres://ready:private-password@"+listener.Addr().String()+"/db?sslmode=disable")
			ctx, cancel := context.WithDeadline(t.Context(), deadline)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDatabaseReadyProcess$")
			cmd.Env = append(os.Environ(), "DATABASE_READY_TEST_PROCESS=1")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			})
			conn, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { conn.Close() })
			if err = conn.SetReadDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			var startup [1]byte
			if _, err = io.ReadFull(conn, startup[:]); err != nil {
				t.Fatal(err)
			}
			if err = cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			var exitErr *exec.ExitError
			if err = cmd.Wait(); !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
				t.Fatalf("process error = %v, stderr = %q, want exit status 1", err, stderr.String())
			}
			if message := stderr.String(); !strings.Contains(message, "PostgreSQL readiness connection failed") || strings.Contains(message, "private-password") {
				t.Fatalf("stderr = %q, want sanitized cancellation failure", message)
			}
		})
	}
}

func TestDatabaseReadyProcess(t *testing.T) {
	if os.Getenv("DATABASE_READY_TEST_PROCESS") != "1" {
		return
	}
	os.Args = []string{"database-ready", "--timeout-seconds=60"}
	main()
}
