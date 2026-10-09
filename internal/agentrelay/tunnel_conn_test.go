// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

// deadlineWait is long enough that a correct implementation never trips it on
// a busy CI machine, and is only ever hit when a wakeup is genuinely lost.
const deadlineWait = 5 * time.Second

// The tests here cover what only a real gRPC stream can prove: how the Dial
// adapter maps gRPC frames, half-close, and flow control onto the shared
// tunnelconn behavior. The net.Conn semantics themselves are covered in
// package tunnelconn against a fake stream.

// TestTunnelConnReadReportsUpstreamEOF covers the adapter's EOF handoff: the
// Agent ends the stream when the target closes, and Read must surface that as
// io.EOF rather than a generic failure.
func TestTunnelConnReadReportsUpstreamEOF(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	if _, writeErr := conn.Write([]byte("ping")); writeErr != nil {
		t.Fatalf("Write() error = %v", writeErr)
	}
	// The echo server closes only after it sees EOF, so this is what turns the
	// upstream close into a read-side EOF.
	if closeWriteErr := conn.CloseWrite(); closeWriteErr != nil {
		t.Fatalf("CloseWrite() error = %v", closeWriteErr)
	}

	data, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if string(data) != "ping" {
		t.Fatalf("ReadAll() = %q, want %q", data, "ping")
	}
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() after upstream EOF error = %v, want io.EOF", err)
	}
}

// TestTunnelConnWriteAfterHalfCloseIsRejected proves end to end that gRPC's
// CloseSend reaches the target as a FIN and that nothing written afterwards
// escapes onto the wire.
func TestTunnelConnWriteAfterHalfCloseIsRejected(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	if _, writeErr := conn.Write([]byte("before")); writeErr != nil {
		t.Fatalf("Write() before CloseWrite error = %v", writeErr)
	}
	if closeWriteErr := conn.CloseWrite(); closeWriteErr != nil {
		t.Fatalf("CloseWrite() error = %v", closeWriteErr)
	}
	if _, writeErr := conn.Write([]byte("after")); !errors.Is(writeErr, io.ErrClosedPipe) {
		t.Fatalf("Write() after CloseWrite error = %v, want io.ErrClosedPipe", writeErr)
	}

	// The echo server returns everything it received before the FIN, so this
	// proves the rejected payload never reached the target.
	echoed, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if string(echoed) != "before" {
		t.Fatalf("target received %q, want \"before\"; a write escaped past the half-close", echoed)
	}
}

// TestTunnelConnWriteDeadlineInterruptsBlockedWrite covers a Write parked in
// a real SendMsg. The capturing server never reads its upstream socket, so once
// the socket buffer and the HTTP/2 window fill, SendMsg stops making progress
// and only the deadline can end the Write.
func TestTunnelConnWriteDeadlineInterruptsBlockedWrite(t *testing.T) {
	accepted := make(chan net.Conn, 1)
	upstream := startCapturingServer(t, accepted)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()
	serverConn := <-accepted
	defer serverConn.Close()

	if err := conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	// Far larger than the bufconn buffer, the HTTP/2 window, and the upstream
	// socket buffer combined, so this cannot drain before the deadline.
	payload := make([]byte, 64<<20)

	type writeResult struct {
		n   int
		err error
	}
	results := make(chan writeResult, 1)
	go func() {
		n, writeErr := conn.Write(payload)
		results <- writeResult{n: n, err: writeErr}
	}()

	select {
	case result := <-results:
		if !errors.Is(result.err, os.ErrDeadlineExceeded) {
			t.Fatalf("Write() error = %v, want os.ErrDeadlineExceeded", result.err)
		}
		if result.n < 0 || result.n > len(payload) {
			t.Fatalf("Write() n = %d, want within [0, %d]", result.n, len(payload))
		}
		if result.n == len(payload) {
			t.Fatal("Write() reported a full write despite exceeding its deadline")
		}
	case <-time.After(deadlineWait):
		t.Fatal("Write() blocked on a full window was never interrupted by its deadline")
	}
}

// TestTunnelConnAddrs covers the net.Addr surface, which SSH includes in host
// key errors and audit output.
func TestTunnelConnAddrs(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	if got := conn.RemoteAddr().String(); got != upstream.String() {
		t.Fatalf("RemoteAddr() = %q, want %q", got, upstream.String())
	}
	if got := conn.LocalAddr().String(); got != "agent" {
		t.Fatalf("LocalAddr() = %q, want %q", got, "agent")
	}
	if got := conn.RemoteAddr().Network(); got != tunnelNetwork {
		t.Fatalf("Network() = %q, want %q", got, tunnelNetwork)
	}
}
