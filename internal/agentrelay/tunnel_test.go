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
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
)

// defaultTestMaxConcurrentTunnels is generous enough that ordinary tests never
// hit the concurrency cap; TestTunnelCapsConcurrentTunnels sets its own low cap.
const defaultTestMaxConcurrentTunnels = 64

func TestTunnelEchoesLargePayloadAndPropagatesHalfClose(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	// Larger than both tunnelChunkSize and default HTTP/2 windows, so chunking
	// and flow control are exercised.
	payload := make([]byte, 512*1024)
	if _, err := rand.Read(payload); err != nil {
		t.Fatalf("rand.Read() error = %v", err)
	}
	received := make(chan []byte, 1)
	readErrors := make(chan error, 1)
	go func() {
		data, readErr := io.ReadAll(conn)
		readErrors <- readErr
		received <- data
	}()

	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	// The echo server only closes after it sees EOF, so ReadAll finishing
	// proves the half-close reached the upstream.
	if err := conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}
	if err := <-readErrors; err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if got := <-received; !bytes.Equal(got, payload) {
		t.Fatalf("echoed %d bytes, want %d identical bytes", len(got), len(payload))
	}
}

func TestTunnelIsInteractive(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	for _, message := range []string{"first", "second"} {
		if _, err := conn.Write([]byte(message)); err != nil {
			t.Fatalf("Write(%q) error = %v", message, err)
		}
		reply := make([]byte, len(message))
		if _, err := io.ReadFull(conn, reply); err != nil {
			t.Fatalf("ReadFull() after %q error = %v", message, err)
		}
		if string(reply) != message {
			t.Fatalf("reply = %q, want %q", reply, message)
		}
	}
}

func TestTunnelRejectsDisallowedTargetWithoutDialing(t *testing.T) {
	accepted := make(chan net.Conn, 1)
	upstream := startCapturingServer(t, accepted)
	policy, err := ParseTunnelPolicy("10.0.0.0/8", strconv.Itoa(upstream.Port))
	if err != nil {
		t.Fatalf("ParseTunnelPolicy() error = %v", err)
	}
	agent := startTunnelServer(t, policy)

	_, err = DialTunnel(context.Background(), agent, upstream.String())
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("DialTunnel() code = %v, want PermissionDenied; error = %v", status.Code(err), err)
	}
	select {
	case <-accepted:
		t.Fatal("upstream accepted a connection for a denied target")
	default:
	}
}

func TestTunnelRejectsMalformedTarget(t *testing.T) {
	agent := startTunnelServer(t, allowLoopback(t, 22))

	_, err := DialTunnel(context.Background(), agent, "127.0.0.1")
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("DialTunnel() code = %v, want InvalidArgument; error = %v", status.Code(err), err)
	}
}

func TestTunnelReportsUnreachableTarget(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() error = %v", err)
	}
	address := listener.Addr().(*net.TCPAddr)
	listener.Close()
	agent := startTunnelServer(t, allowLoopback(t, address.Port))

	_, err = DialTunnel(context.Background(), agent, address.String())
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("DialTunnel() code = %v, want Unavailable; error = %v", status.Code(err), err)
	}
}

func TestTunnelCloseReleasesUpstream(t *testing.T) {
	accepted := make(chan net.Conn, 1)
	upstream := startCapturingServer(t, accepted)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	server := <-accepted
	defer server.Close()

	if err := conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := server.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("upstream Read() after tunnel Close error = %v, want EOF", err)
	}
}

// TestTunnelCloseAfterHalfCloseReleasesUpstream targets a specific hang: once
// the client half-closes, the handler's client-side done channel goes nil, so
// only the upstream side (or the client fully cancelling) can end the
// session. The capturing server never reads, writes, or closes on its own, so
// a network-observable signal (e.g. the peer seeing EOF) can't tell the
// difference: the client's own CloseWrite already produces that EOF via the
// half-close alone, regardless of whether the later Close is ever noticed.
// Detecting the leak instead requires proving the handler itself returns:
// GracefulStop only completes once every in-flight handler has returned, so
// it blocks forever if the handler is stuck.
func TestTunnelCloseAfterHalfCloseReleasesUpstream(t *testing.T) {
	accepted := make(chan net.Conn, 1)
	upstream := startCapturingServer(t, accepted)

	tunnel, err := NewTunnelServer(allowLoopback(t, upstream.Port), defaultTestMaxConcurrentTunnels, slogt.New(t))
	if err != nil {
		t.Fatalf("NewTunnelServer() error = %v", err)
	}
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.ForceServerCodec(rawCodec{}))
	tunnel.Register(server)
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil {
			t.Errorf("tunnel Serve() error = %v", serveErr)
		}
	}()
	agent := dialBuffer(t, listener)

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	serverConn := <-accepted
	defer serverConn.Close()

	if err := conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	done := make(chan struct{})
	go func() {
		server.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel handler did not release the upstream connection after Close following CloseWrite; GracefulStop() timed out")
	}
}

// TestTunnelLogsDeniedRequest covers the audit trail for a client holding a
// valid relay certificate that tries to dial outside the allowlist: nothing
// else would ever record that this happened.
func TestTunnelLogsDeniedRequest(t *testing.T) {
	accepted := make(chan net.Conn, 1)
	upstream := startCapturingServer(t, accepted)
	policy, err := ParseTunnelPolicy("10.0.0.0/8", strconv.Itoa(upstream.Port))
	if err != nil {
		t.Fatalf("ParseTunnelPolicy() error = %v", err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	agent := startTunnelServerWithOptions(t, policy, defaultTestMaxConcurrentTunnels, logger)

	_, err = DialTunnel(context.Background(), agent, upstream.String())
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("DialTunnel() code = %v, want PermissionDenied; error = %v", status.Code(err), err)
	}

	found := false
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var entry map[string]any
		if unmarshalErr := json.Unmarshal([]byte(line), &entry); unmarshalErr != nil {
			t.Fatalf("json.Unmarshal(%q) error = %v", line, unmarshalErr)
		}
		if entry["msg"] == "tunnel rejected" && entry["target"] == upstream.String() && entry["outcome"] == codes.PermissionDenied.String() {
			found = true
		}
	}
	if !found {
		t.Fatalf("log output = %s, want a %q line with target %q and outcome %q",
			logs.String(), "tunnel rejected", upstream.String(), codes.PermissionDenied.String())
	}
}

// TestTunnelCapsConcurrentTunnels covers the semaphore that keeps the tunnel
// from exhausting fds, goroutines, and buffers shared with the NICo relay.
func TestTunnelCapsConcurrentTunnels(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServerWithOptions(t, allowLoopback(t, upstream.Port), 1, slogt.New(t))

	first, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() first error = %v", err)
	}

	_, err = DialTunnel(context.Background(), agent, upstream.String())
	if status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("DialTunnel() second code = %v, want ResourceExhausted; error = %v", status.Code(err), err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// The handler releases its semaphore slot asynchronously, after Close
	// returns, so poll instead of assuming the release has already happened.
	deadline := time.After(5 * time.Second)
	for {
		third, dialErr := DialTunnel(context.Background(), agent, upstream.String())
		if dialErr == nil {
			third.Close()
			return
		}
		if status.Code(dialErr) != codes.ResourceExhausted {
			t.Fatalf("DialTunnel() third error = %v, want nil or ResourceExhausted", dialErr)
		}
		select {
		case <-deadline:
			t.Fatal("tunnel slot was not released within 5s of closing the first tunnel")
		default:
		}
	}
}

// TestTunnelCoexistsWithRelay locks the design-note claim that a registered
// service (the tunnel) takes precedence over GRPCRelay's UnknownServiceHandler,
// so both can share one Agent gRPC server.
func TestTunnelCoexistsWithRelay(t *testing.T) {
	upstreamServer := &forgeTestServer{metadata: make(chan metadata.MD, 1)}
	upstreamConnection := startForgeServer(t, upstreamServer)
	metrics := newTestMetrics(t)
	executor, err := NewGRPCExecutor(upstreamConnection, metrics)
	if err != nil {
		t.Fatalf("NewGRPCExecutor() error = %v", err)
	}
	relay, err := NewGRPCRelay(executor, slogt.New(t), metrics)
	if err != nil {
		t.Fatalf("NewGRPCRelay() error = %v", err)
	}

	echoUpstream := startEchoServer(t)
	tunnel, err := NewTunnelServer(allowLoopback(t, echoUpstream.Port), defaultTestMaxConcurrentTunnels, slogt.New(t))
	if err != nil {
		t.Fatalf("NewTunnelServer() error = %v", err)
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(relay.ServerOptions()...)
	tunnel.Register(server)
	go func() {
		if serveErr := server.Serve(listener); serveErr != nil {
			t.Errorf("Serve() error = %v", serveErr)
		}
	}()
	t.Cleanup(server.Stop)
	agent := dialBuffer(t, listener)

	client := nicopb.NewForgeClient(agent)
	response, err := client.Echo(context.Background(), &nicopb.EchoRequest{Message: "hello"})
	if err != nil {
		t.Fatalf("Echo() error = %v", err)
	}
	if response.Message != "hello" {
		t.Fatalf("Echo() message = %q, want hello", response.Message)
	}

	conn, err := DialTunnel(context.Background(), agent, echoUpstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	reply := make([]byte, len("ping"))
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}
	if string(reply) != "ping" {
		t.Fatalf("reply = %q, want %q", reply, "ping")
	}
}

// TestTunnelDialWithoutTargetMetadataIsInvalidArgument opens a raw stream
// directly, bypassing DialTunnel, to cover the metadata-validation path that
// every other test exercises indirectly through a valid or invalid target.
func TestTunnelDialWithoutTargetMetadataIsInvalidArgument(t *testing.T) {
	agent := startTunnelServer(t, allowLoopback(t, 22))

	stream, err := agent.NewStream(context.Background(), &tunnelStreamDesc, tunnelDialMethod, grpc.ForceCodec(rawCodec{}))
	if err != nil {
		t.Fatalf("NewStream() error = %v", err)
	}
	var frame []byte
	if err := stream.RecvMsg(&frame); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("RecvMsg() code = %v, want InvalidArgument; error = %v", status.Code(err), err)
	}
}

func TestNewTunnelServerRequiresValidArguments(t *testing.T) {
	validPolicy := allowLoopback(t, 22)
	tests := []struct {
		name          string
		policy        *TunnelPolicy
		maxConcurrent int
		logger        *slog.Logger
	}{
		{name: "nil policy", policy: nil, maxConcurrent: 1, logger: slogt.New(t)},
		{name: "max concurrent zero", policy: validPolicy, maxConcurrent: 0, logger: slogt.New(t)},
		{name: "max concurrent negative", policy: validPolicy, maxConcurrent: -1, logger: slogt.New(t)},
		{name: "nil logger", policy: validPolicy, maxConcurrent: 1, logger: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewTunnelServer(tt.policy, tt.maxConcurrent, tt.logger); err == nil {
				t.Fatalf("NewTunnelServer(%v, %d, logger=%v) succeeded, want error", tt.policy, tt.maxConcurrent, tt.logger != nil)
			}
		})
	}
}

func allowLoopback(t *testing.T, port int) *TunnelPolicy {
	t.Helper()
	policy, err := ParseTunnelPolicy("127.0.0.0/8", strconv.Itoa(port))
	if err != nil {
		t.Fatalf("ParseTunnelPolicy() error = %v", err)
	}
	return policy
}

func startTunnelServer(t *testing.T, policy *TunnelPolicy) *grpc.ClientConn {
	t.Helper()
	return startTunnelServerWithOptions(t, policy, defaultTestMaxConcurrentTunnels, slogt.New(t))
}

func startTunnelServerWithOptions(t *testing.T, policy *TunnelPolicy, maxConcurrent int, logger *slog.Logger) *grpc.ClientConn {
	t.Helper()
	tunnel, err := NewTunnelServer(policy, maxConcurrent, logger)
	if err != nil {
		t.Fatalf("NewTunnelServer() error = %v", err)
	}
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.ForceServerCodec(rawCodec{}))
	tunnel.Register(server)
	go func() {
		if err := server.Serve(listener); err != nil {
			t.Errorf("tunnel Serve() error = %v", err)
		}
	}()
	t.Cleanup(server.Stop)
	return dialBuffer(t, listener)
}

func startEchoServer(t *testing.T) *net.TCPAddr {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() error = %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr)
}

func startCapturingServer(t *testing.T, accepted chan<- net.Conn) *net.TCPAddr {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() error = %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			accepted <- conn
		}
	}()
	return listener.Addr().(*net.TCPAddr)
}
