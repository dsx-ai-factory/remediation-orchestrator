// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package postgresready

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
)

const testProbeTimeout = 3 * time.Second

// testServer owns one connection and joins its worker before cleanup returns.
// err and protocol observations are read only after Wait synchronizes with it.
type testServer struct {
	listener *net.TCPListener
	worker   sync.WaitGroup
	err      error
}

func newTestServer(t *testing.T, serve func(net.Conn) error) *testServer {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	server := &testServer{listener: listener}
	t.Cleanup(func() {
		listener.Close()
		server.worker.Wait()
	})
	deadline := time.Now().Add(testProbeTimeout + 2*time.Second)
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	server.worker.Go(func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			server.err = acceptErr
			return
		}
		defer conn.Close()
		// The test context is canceled before cleanup, unblocking serve even
		// when Accept races cleanup.
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		if err := conn.SetDeadline(deadline); err != nil {
			server.err = err
			return
		}
		server.err = serve(conn)
	})
	return server
}

func (s *testServer) Wait() error {
	s.worker.Wait()
	return s.err
}

func TestServerCleanupWithoutConnection(t *testing.T) {
	var server *testServer
	if !t.Run("no client", func(t *testing.T) {
		server = newTestServer(t, func(net.Conn) error { return errors.New("unexpected connection") })
	}) {
		t.FailNow()
	}
	if err := server.Wait(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("cleanup error = %v, want listener closed", err)
	}
}

func TestServerCleanupWithBlockedConnection(t *testing.T) {
	parent := t
	var server *testServer
	if !t.Run("client leaves connection open", func(t *testing.T) {
		server = newTestServer(t, func(conn net.Conn) error {
			if _, err := conn.Write([]byte{1}); err != nil {
				return err
			}
			_, err := io.Copy(io.Discard, conn)
			return err
		})
		client, err := net.DialTimeout("tcp", server.listener.Addr().String(), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		// Keep the client open until after the child's server cleanup has joined.
		parent.Cleanup(func() { client.Close() })
		if err := client.SetReadDeadline(time.Now().Add(testProbeTimeout + 2*time.Second)); err != nil {
			t.Fatal(err)
		}
		var ready [1]byte
		if _, err := io.ReadFull(client, ready[:]); err != nil {
			t.Fatal(err)
		}
	}) {
		t.FailNow()
	}
	if err := server.Wait(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("cleanup error = %v, want connection closed", err)
	}
}

func TestRunRejectsInvalidConfigurationWithoutSecrets(t *testing.T) {
	for _, tc := range []struct {
		name string
		dsn  string
	}{
		{name: "missing DSN"},
		{name: "malformed DSN", dsn: "postgres://user:private-password@%invalid/x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := Run(t.Context(), tc.dsn, Options{Timeout: time.Second}, io.Discard); err == nil || strings.Contains(err.Error(), "private-password") {
				t.Fatalf("configuration error = %v, want sanitized failure", err)
			}
		})
	}
}

func TestProbePreservesPGXOptions(t *testing.T) {
	for _, format := range []string{"uri", "keyword"} {
		t.Run(format, func(t *testing.T) {
			var params map[string]string
			var terminated bool
			server := newTestServer(t, func(conn net.Conn) error {
				backend := pgproto3.NewBackend(conn, conn)
				message, err := backend.ReceiveStartupMessage()
				if err != nil {
					return err
				}
				startup, ok := message.(*pgproto3.StartupMessage)
				if !ok {
					return fmt.Errorf("unexpected startup %T", message)
				}
				params = startup.Parameters
				backend.Send(&pgproto3.AuthenticationOk{})
				// pgx requires these settings to safely interpolate simple-protocol parameters.
				backend.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
				backend.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				if err := backend.Flush(); err != nil {
					return err
				}
				for {
					message, err := backend.Receive()
					if err != nil {
						return err
					}
					switch message := message.(type) {
					case *pgproto3.Query:
						if message.String != "SELECT 1" {
							return fmt.Errorf("unexpected query %q", message.String)
						}
						backend.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("?column?"), DataTypeOID: 23, DataTypeSize: 4, TypeModifier: -1}}})
						backend.Send(&pgproto3.DataRow{Values: [][]byte{[]byte("1")}})
						backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
						backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
					case *pgproto3.Terminate:
						terminated = true
						return nil
					default:
						return fmt.Errorf("unexpected message %T", message)
					}
					if err := backend.Flush(); err != nil {
						return err
					}
				}
			})
			address := server.listener.Addr().(*net.TCPAddr)
			options := "statement_cache_capacity=16 description_cache_capacity=8 default_query_exec_mode=simple_protocol statement_timeout=60000"
			dsn := fmt.Sprintf("host=127.0.0.1 port=%d user=ready password=private-password dbname=unmigrated sslmode=disable %s", address.Port, options)
			if format == "uri" {
				dsn = fmt.Sprintf("postgres://ready:private-password@%s/unmigrated?sslmode=disable&%s", address.String(), strings.ReplaceAll(options, " ", "&"))
			}
			if err := check(t.Context(), dsn, testProbeTimeout, connectPostgres); err != nil {
				t.Error(err)
			}
			if err := server.Wait(); err != nil || !terminated {
				t.Fatalf("server error = %v, terminated = %v", err, terminated)
			}
			if params["statement_timeout"] != "60000" {
				t.Fatalf("startup params = %v, want statement_timeout", params)
			}
			for _, option := range []string{"statement_cache_capacity", "description_cache_capacity", "default_query_exec_mode"} {
				if _, ok := params[option]; ok {
					t.Fatalf("pgx client option %s sent to server", option)
				}
			}
		})
	}
}

type testConnection struct {
	ctx                  context.Context
	waitForCancellation  bool
	waitForCloseDeadline bool
	queryErr, closeErr   error
	value                int
	closed               bool
}

func (c *testConnection) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	c.ctx = ctx
	return c
}

func (c *testConnection) Scan(dest ...any) error {
	if c.waitForCancellation {
		<-c.ctx.Done()
		return c.ctx.Err()
	}
	*dest[0].(*int) = c.value
	return c.queryErr
}

func (c *testConnection) Close(ctx context.Context) error {
	if c.waitForCloseDeadline {
		<-ctx.Done()
	}
	c.closed = true
	return c.closeErr
}

func TestProbeFailureCleanupAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name               string
		value              int
		queryErr, closeErr error
		want               string
	}{
		{name: "query", queryErr: errors.New("private-password"), want: "SELECT 1 failed"},
		{name: "wrong result", value: 2, want: "SELECT 1 failed"},
		{name: "cleanup", value: 1, closeErr: errors.New("private-password"), want: "cleanup failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &testConnection{value: tc.value, queryErr: tc.queryErr, closeErr: tc.closeErr}
			err := check(t.Context(), "postgres://ready:private-password@localhost/db", time.Second, func(ctx context.Context, cfg *pgx.ConnConfig) (connection, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("missing attempt deadline")
				}
				return conn, nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-password") || !conn.closed {
				t.Fatalf("probe error %v, closed=%v", err, conn.closed)
			}
		})
	}
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		err := check(ctx, "postgres://localhost/db", time.Second, func(ctx context.Context, _ *pgx.ConnConfig) (connection, error) {
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Errorf("context error = %v, want canceled", ctx.Err())
			}
			return nil, ctx.Err()
		})
		if err == nil {
			t.Fatal("expected failure")
		}
	})
}

func TestProbeDeadline(t *testing.T) {
	for _, phase := range []string{"connect", "query"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				conn := &testConnection{waitForCancellation: true}
				err := check(t.Context(), "postgres://localhost/db", time.Second, func(ctx context.Context, _ *pgx.ConnConfig) (connection, error) {
					if phase == "connect" {
						<-ctx.Done()
						return nil, ctx.Err()
					}
					return conn, nil
				})
				want := "PostgreSQL readiness connection failed"
				if phase == "query" {
					want = "PostgreSQL authenticated SELECT 1 failed"
				}
				if err == nil || err.Error() != want {
					t.Fatalf("deadline error = %v, want %q", err, want)
				}
				if elapsed := time.Since(started); elapsed != time.Second {
					t.Fatalf("elapsed = %v, want 1s", elapsed)
				}
				if phase == "query" && (!conn.closed || !errors.Is(conn.ctx.Err(), context.DeadlineExceeded)) {
					t.Fatalf("query context = %v, closed = %v", conn.ctx.Err(), conn.closed)
				}
			})
		})
	}
}

func TestProbeCancelsStalledConnectionAndClosesSocket(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := newTestServer(t, func(conn net.Conn) error {
		backend := pgproto3.NewBackend(conn, conn)
		if _, err := backend.ReceiveStartupMessage(); err != nil {
			return err
		}
		cancel()
		_, err := io.Copy(io.Discard, conn)
		return err
	})
	probeErr := check(ctx, "postgres://ready:private-password@"+server.listener.Addr().String()+"/db?sslmode=disable", testProbeTimeout, connectPostgres)
	if probeErr == nil || strings.Contains(probeErr.Error(), "private-password") {
		t.Fatalf("stalled connection error = %v", probeErr)
	}
	if err := server.Wait(); err != nil {
		t.Fatalf("server socket was not closed: %v", err)
	}
}

func TestProbeSanitizesServerAuthenticationFailure(t *testing.T) {
	server := newTestServer(t, func(conn net.Conn) error {
		backend := pgproto3.NewBackend(conn, conn)
		if _, err := backend.ReceiveStartupMessage(); err != nil {
			return err
		}
		backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "28P01", Message: "authentication failed: private-password"})
		return backend.Flush()
	})
	probeErr := check(t.Context(), "postgres://ready:private-password@"+server.listener.Addr().String()+"/db?sslmode=disable", testProbeTimeout, connectPostgres)
	if probeErr == nil || strings.Contains(probeErr.Error(), "private-password") {
		t.Fatalf("authentication error = %v, want sanitized failure", probeErr)
	}
	if err := server.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestProbeCancelsStalledQueryAndClosesSocket(t *testing.T) {
	// pgx may queue a second connection for CancelRequest. Fixture cleanup closes
	// the listener to release that socket after the session-close assertion.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := newTestServer(t, func(conn net.Conn) error {
		backend := pgproto3.NewBackend(conn, conn)
		if _, err := backend.ReceiveStartupMessage(); err != nil {
			return err
		}
		backend.Send(&pgproto3.AuthenticationOk{})
		backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if err := backend.Flush(); err != nil {
			return err
		}
		message, err := backend.Receive()
		if err != nil {
			return err
		}
		if _, ok := message.(*pgproto3.Parse); !ok {
			return fmt.Errorf("expected query Parse, got %T", message)
		}
		// Cancel only after the query starts, independently of dial/auth scheduling.
		cancel()
		_, err = io.Copy(io.Discard, conn)
		return err
	})
	probeErr := check(ctx, "postgres://ready:private-password@"+server.listener.Addr().String()+"/db?sslmode=disable", testProbeTimeout, connectPostgres)
	if probeErr == nil || !strings.Contains(probeErr.Error(), "SELECT 1 failed") || strings.Contains(probeErr.Error(), "private-password") {
		t.Fatalf("stalled query error = %v, want sanitized query failure", probeErr)
	}
	if err := server.Wait(); err != nil {
		t.Fatalf("query socket was not closed: %v", err)
	}
}
