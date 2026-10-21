// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package callhome

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/tunnelconn"
)

// tunnelTestWait is long enough that a correct implementation never trips it
// on a busy CI machine, and is only ever hit when a wakeup is genuinely lost.
const tunnelTestWait = 5 * time.Second

const tunnelTestTarget = "127.0.0.1:22"

// The tests here cover the call-home handshake and how TunnelMessage payloads
// map onto the shared tunnelconn behavior. The net.Conn semantics themselves
// are covered in package tunnelconn against a fake stream.

// tunnelConnFixture stands in for the Agent side of an attached Tunnel RPC.
// The close callback cancels the stream context, which is what the production
// callback ultimately does by ending the server handler.
type tunnelConnFixture struct {
	conn   *tunnelconn.Conn
	stream *fakeServerTunnelStream
}

func newTunnelConnFixture(t *testing.T) *tunnelConnFixture {
	t.Helper()
	streamCtx, cancelStream := context.WithCancel(t.Context())
	fixture := &tunnelConnFixture{stream: newFakeServerTunnelStream(streamCtx)}
	fixture.stream.received <- connectedTunnelMessage()
	conn, err := newCallHomeTunnelConn(t.Context(), tunnelTestTarget, fixture.stream, cancelStream)
	if err != nil {
		t.Fatalf("newCallHomeTunnelConn() error = %v", err)
	}
	fixture.conn = conn
	t.Cleanup(func() { _ = conn.Close() })
	return fixture
}

func (f *tunnelConnFixture) awaitSent(t *testing.T) *callhomev1.TunnelMessage {
	t.Helper()
	select {
	case message := <-f.stream.sent:
		return message
	case <-time.After(tunnelTestWait):
		t.Fatal("tunnel sent no message")
		return nil
	}
}

func connectedTunnelMessage() *callhomev1.TunnelMessage {
	return &callhomev1.TunnelMessage{Payload: &callhomev1.TunnelMessage_Connected{Connected: &callhomev1.TunnelConnected{}}}
}

func dataTunnelMessage(data []byte) *callhomev1.TunnelMessage {
	return &callhomev1.TunnelMessage{Payload: &callhomev1.TunnelMessage_Data{Data: &callhomev1.TunnelData{Data: data}}}
}

func closeWriteTunnelMessage() *callhomev1.TunnelMessage {
	return &callhomev1.TunnelMessage{Payload: &callhomev1.TunnelMessage_CloseWrite{CloseWrite: &callhomev1.TunnelCloseWrite{}}}
}

func errorTunnelMessage(code callhomev1.ErrorCode, message string, retryable bool) *callhomev1.TunnelMessage {
	return &callhomev1.TunnelMessage{Payload: &callhomev1.TunnelMessage_Error{Error: &callhomev1.RelayError{
		Code: code, Message: message, Retryable: retryable,
	}}}
}

func TestCallHomeTunnelConnReportsRelayErrorBeforeConnected(t *testing.T) {
	stream := newFakeServerTunnelStream(t.Context())
	stream.received <- errorTunnelMessage(callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE, "dial tunnel target: refused", true)

	_, err := newCallHomeTunnelConn(t.Context(), tunnelTestTarget, stream, func() {})
	var relayErr *RelayError
	if !errors.As(err, &relayErr) {
		t.Fatalf("newCallHomeTunnelConn() error = %v, want *RelayError", err)
	}
	if relayErr.Code != callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE || !relayErr.Retryable || relayErr.Message != "dial tunnel target: refused" {
		t.Fatalf("relay error = %+v, want UPSTREAM_UNAVAILABLE retryable with the Agent's message", relayErr)
	}
}

func TestCallHomeTunnelConnRejectsDataBeforeConnected(t *testing.T) {
	stream := newFakeServerTunnelStream(t.Context())
	stream.received <- dataTunnelMessage([]byte("early"))

	_, err := newCallHomeTunnelConn(t.Context(), tunnelTestTarget, stream, func() {})
	var relayErr *RelayError
	if err == nil || errors.As(err, &relayErr) {
		t.Fatalf("newCallHomeTunnelConn() error = %v, want a non-relay error for data before Connected", err)
	}
}

// TestCallHomeTunnelConnSetupCancellationClosesStream covers the Agent never
// confirming the connection: the setup context is the only way out, and the
// stream must be released so the server handler does not pin the session.
func TestCallHomeTunnelConnSetupCancellationClosesStream(t *testing.T) {
	streamCtx, cancelStream := context.WithCancel(t.Context())
	stream := newFakeServerTunnelStream(streamCtx)
	var closeCalls atomic.Int32
	setupCtx, cancelSetup := context.WithCancel(t.Context())

	done := make(chan error, 1)
	go func() {
		_, err := newCallHomeTunnelConn(setupCtx, tunnelTestTarget, stream, func() {
			closeCalls.Add(1)
			cancelStream()
		})
		done <- err
	}()
	cancelSetup()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("newCallHomeTunnelConn() error = %v, want context.Canceled", err)
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("newCallHomeTunnelConn() did not return after setup cancellation")
	}
	if got := closeCalls.Load(); got != 1 {
		t.Fatalf("closeStream called %d times, want 1", got)
	}
}

// TestCallHomeTunnelConnWriteAndCloseWriteMapToMessages covers the send-side
// mapping: data frames become TunnelData and the half-close becomes an explicit
// TunnelCloseWrite, since this transport has no gRPC half-close to lean on.
func TestCallHomeTunnelConnWriteAndCloseWriteMapToMessages(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if _, err := fixture.conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := fixture.conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}

	if got := string(fixture.awaitSent(t).GetData().GetData()); got != "ping" {
		t.Fatalf("first message data = %q, want ping", got)
	}
	if fixture.awaitSent(t).GetCloseWrite() == nil {
		t.Fatal("CloseWrite() did not send a TunnelCloseWrite message")
	}
}

// TestCallHomeTunnelConnReadMapsCloseWriteToEOF covers the receive-side
// half-close: the Agent's TunnelCloseWrite must surface as io.EOF only after
// the data ahead of it has been drained.
func TestCallHomeTunnelConnReadMapsCloseWriteToEOF(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	fixture.stream.received <- dataTunnelMessage([]byte("hello"))
	fixture.stream.received <- closeWriteTunnelMessage()

	buffer := make([]byte, 5)
	if _, err := io.ReadFull(fixture.conn, buffer); err != nil || string(buffer) != "hello" {
		t.Fatalf("ReadFull() = %q, %v, want hello", buffer, err)
	}
	if _, err := fixture.conn.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() after Agent half-close error = %v, want io.EOF", err)
	}
}

// TestCallHomeTunnelConnReadSurfacesRelayErrorAfterData covers the Agent
// reporting an upstream failure mid-session: buffered data is still delivered
// and the typed error follows it, so callers can distinguish a relay fault
// from a clean half-close.
func TestCallHomeTunnelConnReadSurfacesRelayErrorAfterData(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	fixture.stream.received <- dataTunnelMessage([]byte("partial"))
	fixture.stream.received <- errorTunnelMessage(callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE, "upstream reset", false)

	buffer := make([]byte, 7)
	if _, err := io.ReadFull(fixture.conn, buffer); err != nil || string(buffer) != "partial" {
		t.Fatalf("ReadFull() = %q, %v, want partial", buffer, err)
	}
	_, err := fixture.conn.Read(buffer)
	var relayErr *RelayError
	if !errors.As(err, &relayErr) || relayErr.Code != callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE {
		t.Fatalf("Read() error = %v, want *RelayError UPSTREAM_UNAVAILABLE", err)
	}
}

// eofStream delivers its buffered messages and then reports a bare stream
// end, the way gRPC does when the Agent handler returns without an error.
type eofStream struct{ *fakeServerTunnelStream }

func (s *eofStream) Recv() (*callhomev1.TunnelMessage, error) {
	select {
	case message := <-s.received:
		return message, nil
	default:
		return nil, io.EOF
	}
}

// TestCallHomeTunnelConnBareStreamEndIsNotEOF pins the distinction a reader
// needs for retry classification: a deliberate half-close arrives as a
// CloseWrite message (io.EOF), while a stream that just ends is a transport
// failure. Collapsing both into io.EOF made a dead Agent stream look like a
// clean shutdown.
func TestCallHomeTunnelConnBareStreamEndIsNotEOF(t *testing.T) {
	stream := &eofStream{newFakeServerTunnelStream(t.Context())}
	stream.received <- connectedTunnelMessage()
	conn, err := newCallHomeTunnelConn(t.Context(), tunnelTestTarget, stream, func() {})
	if err != nil {
		t.Fatalf("newCallHomeTunnelConn() error = %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	_, err = conn.Read(make([]byte, 1))
	if !errors.Is(err, ErrTunnelStreamClosed) {
		t.Fatalf("Read() after bare stream end error = %v, want ErrTunnelStreamClosed", err)
	}
	if errors.Is(err, io.EOF) {
		t.Fatal("a bare stream end must not read as a clean half-close")
	}
}

func TestCallHomeTunnelConnReadRejectsUnexpectedMessage(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	fixture.stream.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Attach{Attach: &callhomev1.TunnelAttach{}},
	}

	_, err := fixture.conn.Read(make([]byte, 1))
	var relayErr *RelayError
	if err == nil || errors.Is(err, io.EOF) || errors.As(err, &relayErr) {
		t.Fatalf("Read() error = %v, want a protocol error for an Attach after Connected", err)
	}
}

// TestCallHomeTunnelConnAddrs covers the net.Addr surface, which SSH includes
// in host key errors and audit output.
func TestCallHomeTunnelConnAddrs(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if got := fixture.conn.RemoteAddr().String(); got != tunnelTestTarget {
		t.Fatalf("RemoteAddr() = %q, want %q", got, tunnelTestTarget)
	}
	if got := fixture.conn.LocalAddr().String(); got != "maestro" {
		t.Fatalf("LocalAddr() = %q, want maestro", got)
	}
	if got := fixture.conn.RemoteAddr().Network(); got != callHomeTunnelNetwork {
		t.Fatalf("Network() = %q, want %q", got, callHomeTunnelNetwork)
	}
}
