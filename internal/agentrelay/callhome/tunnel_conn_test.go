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
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

// tunnelTestWait is long enough that a correct implementation never trips it
// on a busy CI machine, and is only ever hit when a wakeup is genuinely lost.
const tunnelTestWait = 5 * time.Second

const tunnelTestTarget = "127.0.0.1:22"

// tunnelConnFixture stands in for the Agent side of an attached Tunnel RPC.
// The close callback cancels the stream context, which is what the production
// callback ultimately does by ending the server handler. cancelStream is the
// same cancellation without the callback, modelling transport death.
type tunnelConnFixture struct {
	conn         *callHomeTunnelConn
	stream       *fakeServerTunnelStream
	cancelStream context.CancelFunc
	closeCalls   atomic.Int32
}

func newTunnelConnFixture(t *testing.T) *tunnelConnFixture {
	t.Helper()
	streamCtx, cancelStream := context.WithCancel(t.Context())
	fixture := &tunnelConnFixture{stream: newFakeServerTunnelStream(streamCtx), cancelStream: cancelStream}
	fixture.stream.received <- connectedTunnelMessage()
	conn, err := newCallHomeTunnelConn(t.Context(), tunnelTestTarget, fixture.stream, func() {
		fixture.closeCalls.Add(1)
		cancelStream()
	})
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

// TestCallHomeTunnelConnWriteChunksAndCopiesPayload covers the frame size cap
// and the copy that protects the caller's buffer, which gRPC may still
// reference after Send returns.
func TestCallHomeTunnelConnWriteChunksAndCopiesPayload(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	payload := make([]byte, callHomeTunnelChunkSize+1000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}

	n, err := fixture.conn.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("Write() = %d, %v, want %d, nil", n, err, len(payload))
	}

	first := fixture.awaitSent(t).GetData().GetData()
	second := fixture.awaitSent(t).GetData().GetData()
	if len(first) != callHomeTunnelChunkSize || len(second) != 1000 {
		t.Fatalf("frame sizes = %d, %d, want %d, 1000", len(first), len(second), callHomeTunnelChunkSize)
	}
	if !bytes.Equal(append(append([]byte{}, first...), second...), payload) {
		t.Fatal("reassembled frames do not match the written payload")
	}

	payload[0] ^= 0xff
	if first[0] == payload[0] {
		t.Fatal("sent frame aliases the caller's buffer")
	}
}

// TestCallHomeTunnelConnWriteSendsWholeFramesOnChunkBoundary covers the chunk
// loop at an exact multiple of the frame cap, where an off-by-one would append
// a trailing empty frame that the Agent would relay as a stray zero-byte write.
func TestCallHomeTunnelConnWriteSendsWholeFramesOnChunkBoundary(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	payload := make([]byte, 2*callHomeTunnelChunkSize)

	if n, err := fixture.conn.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("Write() = %d, %v, want %d, nil", n, err, len(payload))
	}
	for i := range 2 {
		if got := len(fixture.awaitSent(t).GetData().GetData()); got != callHomeTunnelChunkSize {
			t.Fatalf("frame %d size = %d, want %d", i, got, callHomeTunnelChunkSize)
		}
	}
	select {
	case message := <-fixture.stream.sent:
		t.Fatalf("trailing frame after an exact chunk multiple: %+v", message)
	default:
	}
}

// TestCallHomeTunnelConnWriteEmptyPayloadSendsNothing covers the net.Conn
// contract for a zero-length write, which must not put an empty data frame on
// the wire.
func TestCallHomeTunnelConnWriteEmptyPayloadSendsNothing(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if n, err := fixture.conn.Write(nil); err != nil || n != 0 {
		t.Fatalf("Write(nil) = %d, %v, want 0, nil", n, err)
	}
	select {
	case message := <-fixture.stream.sent:
		t.Fatalf("empty Write() sent %+v", message)
	default:
	}
}

// TestCallHomeTunnelConnReadSkipsEmptyAgentFrame covers the loop in Read that
// keeps waiting while pendingRead is empty. A single Read must block through
// the empty frame and return real bytes: io.Reader treats a (0, nil) return as
// a no-op that callers may retry forever, and io.ReadFull turns a run of them
// into io.ErrNoProgress.
func TestCallHomeTunnelConnReadSkipsEmptyAgentFrame(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	fixture.stream.received <- dataTunnelMessage(nil)
	fixture.stream.received <- dataTunnelMessage([]byte("real"))

	buffer := make([]byte, 4)
	n, err := fixture.conn.Read(buffer)
	if err != nil {
		t.Fatalf("Read() across an empty frame error = %v", err)
	}
	if n == 0 {
		t.Fatal("Read() returned 0, nil for an empty Agent frame, want it to wait for data")
	}
	if string(buffer[:n]) != "real" {
		t.Fatalf("Read() = %q, want real", buffer[:n])
	}
}

// TestCallHomeTunnelConnReadSplitsFrameAcrossShortReads covers pendingRead:
// a frame larger than the caller's buffer must be handed out in order across
// reads, and the Agent's half-close must only surface once the data is drained.
func TestCallHomeTunnelConnReadSplitsFrameAcrossShortReads(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	fixture.stream.received <- dataTunnelMessage([]byte("hello world"))
	fixture.stream.received <- closeWriteTunnelMessage()

	buffer := make([]byte, 5)
	if n, err := fixture.conn.Read(buffer); err != nil || string(buffer[:n]) != "hello" {
		t.Fatalf("first Read() = %q, %v, want hello", buffer[:n], err)
	}
	buffer = make([]byte, 16)
	if n, err := fixture.conn.Read(buffer); err != nil || string(buffer[:n]) != " world" {
		t.Fatalf("second Read() = %q, %v, want \" world\"", buffer[:n], err)
	}
	if _, err := fixture.conn.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() after Agent half-close error = %v, want io.EOF", err)
	}
	if _, err := fixture.conn.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatalf("repeated Read() after EOF error = %v, want io.EOF", err)
	}
}

// TestCallHomeTunnelConnReadDeadlineLeavesConnUsable is the behaviour SSH
// keepalives depend on: a read that times out must not consume a frame or
// poison the stream.
func TestCallHomeTunnelConnReadDeadlineLeavesConnUsable(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	if _, err := fixture.conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
	}

	if err := fixture.conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("SetReadDeadline(zero) error = %v", err)
	}
	fixture.stream.received <- dataTunnelMessage([]byte("pong"))
	reply := make([]byte, 4)
	if _, err := io.ReadFull(fixture.conn, reply); err != nil || string(reply) != "pong" {
		t.Fatalf("ReadFull() after read timeout = %q, %v, want pong", reply, err)
	}
}

// TestCallHomeTunnelConnReadDeadlineSetWhileBlocked covers the net.Conn
// contract that SetReadDeadline interrupts a Read that is already parked.
func TestCallHomeTunnelConnReadDeadlineSetWhileBlocked(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	reading := make(chan struct{})
	readErrors := make(chan error, 1)
	go func() {
		close(reading)
		_, err := fixture.conn.Read(make([]byte, 1))
		readErrors <- err
	}()
	<-reading

	if err := fixture.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	select {
	case err := <-readErrors:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("Read() blocked before SetReadDeadline was never interrupted")
	}
}

// TestCallHomeTunnelConnPastDeadlineFailsFast covers the fast path where the
// deadline is already in the past on entry, so neither call touches the
// pumps and nothing reaches the Agent.
func TestCallHomeTunnelConnPastDeadlineFailsFast(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("SetDeadline() error = %v", err)
	}
	if _, err := fixture.conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
	}
	if _, err := fixture.conn.Write([]byte("ping")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Write() error = %v, want os.ErrDeadlineExceeded", err)
	}
	select {
	case message := <-fixture.stream.sent:
		t.Fatalf("expired Write() still sent %+v", message)
	default:
	}
}

// TestCallHomeTunnelConnWriteDeadlineLeavesConnUsable pairs with the read
// case: a write deadline that never fires must not disturb the write it
// guards, and clearing it must leave the send path working.
func TestCallHomeTunnelConnWriteDeadlineLeavesConnUsable(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.SetWriteDeadline(time.Now().Add(tunnelTestWait)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	if _, err := fixture.conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := fixture.conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("SetWriteDeadline(zero) error = %v", err)
	}
	if _, err := fixture.conn.Write([]byte("pong")); err != nil {
		t.Fatalf("Write() after clearing deadline error = %v", err)
	}

	first := string(fixture.awaitSent(t).GetData().GetData())
	second := string(fixture.awaitSent(t).GetData().GetData())
	if first != "ping" || second != "pong" {
		t.Fatalf("sent frames = %q, %q, want ping, pong", first, second)
	}
}

// TestCallHomeTunnelConnWriteDeadlineInterruptsBlockedWrite covers a Write
// parked in the send pump. The fake stream's send buffer fills and nothing
// drains it, so only the deadline can end the Write.
func TestCallHomeTunnelConnWriteDeadlineInterruptsBlockedWrite(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	bufferedFrames := cap(fixture.stream.sent)
	payload := make([]byte, (bufferedFrames+4)*callHomeTunnelChunkSize)

	if err := fixture.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	type writeResult struct {
		n   int
		err error
	}
	results := make(chan writeResult, 1)
	go func() {
		n, err := fixture.conn.Write(payload)
		results <- writeResult{n: n, err: err}
	}()

	select {
	case result := <-results:
		if !errors.Is(result.err, os.ErrDeadlineExceeded) {
			t.Fatalf("Write() error = %v, want os.ErrDeadlineExceeded", result.err)
		}
		// Exactly the buffered frames land before the next Send parks.
		if want := bufferedFrames * callHomeTunnelChunkSize; result.n != want {
			t.Fatalf("Write() n = %d, want %d", result.n, want)
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("Write() blocked on a full stream was never interrupted by its deadline")
	}
}

// TestCallHomeTunnelConnCloseReleasesBlockedRead covers a Read parked when the
// tunnel is closed, which must report net.ErrClosed rather than hang, and
// every later call must fail the same way.
func TestCallHomeTunnelConnCloseReleasesBlockedRead(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	reading := make(chan struct{})
	readErrors := make(chan error, 1)
	go func() {
		close(reading)
		_, err := fixture.conn.Read(make([]byte, 1))
		readErrors <- err
	}()
	<-reading

	if err := fixture.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case err := <-readErrors:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("parked Read() error = %v, want net.ErrClosed", err)
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("Read() parked at Close was never released")
	}

	if _, err := fixture.conn.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Read() after Close error = %v, want net.ErrClosed", err)
	}
	if _, err := fixture.conn.Write([]byte("ping")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Write() after Close error = %v, want net.ErrClosed", err)
	}
	if err := fixture.conn.CloseWrite(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("CloseWrite() after Close error = %v, want net.ErrClosed", err)
	}
}

// parkSendPump leaves the send pump blocked inside Send with a full stream
// buffer, so a later submit cannot hand off its request. The write deadline is
// what makes this deterministic: Write only reports os.ErrDeadlineExceeded
// once the pump has stopped draining c.send.
func parkSendPump(t *testing.T, fixture *tunnelConnFixture) {
	t.Helper()
	payload := make([]byte, (cap(fixture.stream.sent)+4)*callHomeTunnelChunkSize)
	if err := fixture.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	if _, err := fixture.conn.Write(payload); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("setup Write() error = %v, want os.ErrDeadlineExceeded", err)
	}
	if err := fixture.conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("SetWriteDeadline(zero) error = %v", err)
	}
}

// TestCallHomeTunnelConnCloseReleasesPendingSend pins the net.Conn rule that a
// local Close outranks whatever the transport reported, on the send path that
// Write and CloseWrite share.
//
// It drives submit directly because the public entry points cannot reach this
// state on demand: Write and CloseWrite both check isClosed on entry, so a
// racing Close is usually observed there and the parked case is never
// exercised. submit with a nil timeout is what CloseWrite passes, leaving
// c.closed as the only arm that can release it once the pump stops draining.
func TestCallHomeTunnelConnCloseReleasesPendingSend(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	parkSendPump(t, fixture)

	submitErrors := make(chan error, 1)
	go func() {
		submitErrors <- fixture.conn.submit(callHomeTunnelSend{halfClose: true}, nil)
	}()

	if err := fixture.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case err := <-submitErrors:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("submit() interrupted by Close error = %v, want net.ErrClosed", err)
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("submit() parked on the send pump was never released by Close")
	}
}

// TestCallHomeTunnelConnCloseWriteAfterCloseReportsErrClosed is the public-API
// half: once the caller has closed the tunnel, the half-close reports
// net.ErrClosed rather than the stream error that Close provoked.
func TestCallHomeTunnelConnCloseWriteAfterCloseReportsErrClosed(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	parkSendPump(t, fixture)

	if err := fixture.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	closeWriteErrors := make(chan error, 1)
	go func() { closeWriteErrors <- fixture.conn.CloseWrite() }()
	select {
	case err := <-closeWriteErrors:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("CloseWrite() after Close error = %v, want net.ErrClosed", err)
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("CloseWrite() after Close parked on the send pump")
	}
}

// TestCallHomeTunnelConnCloseStopsBothPumps documents the closeStream contract:
// Close alone cannot wake the receive pump, which is parked in Recv, so a
// callback that fails to end the stream leaks a goroutine per tunnel.
func TestCallHomeTunnelConnCloseStopsBothPumps(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case <-fixture.conn.sendDone:
	case <-time.After(tunnelTestWait):
		t.Fatal("send pump did not exit after Close")
	}
	select {
	case _, ok := <-fixture.conn.recv:
		if ok {
			t.Fatal("receive pump delivered a frame after Close")
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("receive pump did not exit after Close; closeStream must end the stream")
	}
}

// TestCallHomeTunnelConnWriteReportsBytesAcceptedBeforeStreamFailure covers the
// partial-write accounting a caller needs when the transport dies mid-payload.
// net.TCPConn reports both the bytes the kernel accepted and the error, and a
// Write spanning several frames must do the same.
func TestCallHomeTunnelConnWriteReportsBytesAcceptedBeforeStreamFailure(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	payload := make([]byte, (cap(fixture.stream.sent)+4)*callHomeTunnelChunkSize)

	// Kill the stream once the Agent has seen the first frame, so the failure
	// lands partway through the payload rather than before it starts.
	go func() {
		<-fixture.stream.sent
		fixture.cancelStream()
	}()

	n, err := fixture.conn.Write(payload)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Write() error = %v, want context.Canceled from the dead stream", err)
	}
	if n == 0 || n >= len(payload) {
		t.Fatalf("Write() n = %d, want a partial count in (0, %d)", n, len(payload))
	}
	if n%callHomeTunnelChunkSize != 0 {
		t.Fatalf("Write() n = %d, want a whole number of %d-byte frames", n, callHomeTunnelChunkSize)
	}
}

// TestCallHomeTunnelConnCloseIsIdempotent covers the double-Close path, which
// closes a shared channel and would otherwise panic, and proves the stream is
// released exactly once so the server handler is not torn down twice.
func TestCallHomeTunnelConnCloseIsIdempotent(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := fixture.conn.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	select {
	case <-fixture.conn.Done():
	default:
		t.Fatal("Done() is open after Close")
	}
	if got := fixture.closeCalls.Load(); got != 1 {
		t.Fatalf("closeStream called %d times, want 1", got)
	}
}

func TestCallHomeTunnelConnCloseWriteSendsHalfClose(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}
	if fixture.awaitSent(t).GetCloseWrite() == nil {
		t.Fatal("CloseWrite() did not send a TunnelCloseWrite frame")
	}
}

// TestCallHomeTunnelConnWriteAfterHalfCloseIsRejected covers the half-close
// boundary. The Agent has already forwarded a FIN to the target, so a data
// frame arriving afterwards would be written to a closed socket; net.TCPConn
// rejects the equivalent Write with EPIPE and delivers nothing to the peer.
func TestCallHomeTunnelConnWriteAfterHalfCloseIsRejected(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if _, err := fixture.conn.Write([]byte("before")); err != nil {
		t.Fatalf("Write() before CloseWrite error = %v", err)
	}
	if err := fixture.conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}

	n, err := fixture.conn.Write([]byte("after"))
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Write() after CloseWrite error = %v, want io.ErrClosedPipe", err)
	}
	if n != 0 {
		t.Fatalf("Write() after CloseWrite n = %d, want 0", n)
	}

	if got := string(fixture.awaitSent(t).GetData().GetData()); got != "before" {
		t.Fatalf("first frame = %q, want before", got)
	}
	if fixture.awaitSent(t).GetCloseWrite() == nil {
		t.Fatal("second frame is not the half-close")
	}
	select {
	case message := <-fixture.stream.sent:
		t.Fatalf("a frame escaped past the half-close: %+v", message)
	default:
	}
}

// TestCallHomeTunnelConnCloseWriteIsIdempotent matches net.TCPConn, where
// repeated CloseWrite calls succeed without reshutting the send side. A second
// TunnelCloseWrite would be a protocol error for the Agent.
func TestCallHomeTunnelConnCloseWriteIsIdempotent(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.CloseWrite(); err != nil {
		t.Fatalf("first CloseWrite() error = %v", err)
	}
	if err := fixture.conn.CloseWrite(); err != nil {
		t.Fatalf("second CloseWrite() error = %v", err)
	}

	if fixture.awaitSent(t).GetCloseWrite() == nil {
		t.Fatal("CloseWrite() did not send a TunnelCloseWrite frame")
	}
	select {
	case message := <-fixture.stream.sent:
		t.Fatalf("second CloseWrite() sent a duplicate frame: %+v", message)
	default:
	}
}

// TestCallHomeTunnelConnReadSurvivesLocalHalfClose is the SSH shape: having
// sent EOF, the caller still drains whatever the target is replying. Like
// net.TCPConn, a local CloseWrite must leave the read side untouched.
func TestCallHomeTunnelConnReadSurvivesLocalHalfClose(t *testing.T) {
	fixture := newTunnelConnFixture(t)

	if err := fixture.conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}
	fixture.stream.received <- dataTunnelMessage([]byte("still talking"))

	buffer := make([]byte, len("still talking"))
	if _, err := io.ReadFull(fixture.conn, buffer); err != nil {
		t.Fatalf("ReadFull() after local half-close error = %v", err)
	}
	if string(buffer) != "still talking" {
		t.Fatalf("read %q, want \"still talking\"", buffer)
	}
}

// TestCallHomeTunnelConnStreamFailureSurfacesFromEveryCall covers transport
// death without a local Close: the receive pump's error must reach Read, the
// send pump's error must reach Write, and CloseWrite, which passes no
// deadline, must escape via the stopped send pump instead of parking forever.
func TestCallHomeTunnelConnStreamFailureSurfacesFromEveryCall(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	fixture.cancelStream()

	if _, err := fixture.conn.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read() error = %v, want context.Canceled from the dead stream", err)
	}
	if _, err := fixture.conn.Write([]byte("ping")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write() error = %v, want context.Canceled from the dead stream", err)
	}

	closeWriteErrors := make(chan error, 1)
	go func() { closeWriteErrors <- fixture.conn.CloseWrite() }()
	select {
	case err := <-closeWriteErrors:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("CloseWrite() error = %v, want context.Canceled from the dead stream", err)
		}
	case <-time.After(tunnelTestWait):
		t.Fatal("CloseWrite() parked on the stopped send pump")
	}
	if got := fixture.closeCalls.Load(); got != 0 {
		t.Fatalf("closeStream called %d times before Close, want 0", got)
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

	// recvErr is latched, so a caller that retries keeps seeing the relay fault
	// rather than a generic failure once the pump has gone.
	_, repeated := fixture.conn.Read(buffer)
	var repeatedRelayErr *RelayError
	if !errors.As(repeated, &repeatedRelayErr) || repeatedRelayErr.Code != relayErr.Code {
		t.Fatalf("repeated Read() error = %v, want the same *RelayError", repeated)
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
	if got := fixture.conn.RemoteAddr().Network(); got != "maestro-agent-call-home" {
		t.Fatalf("Network() = %q, want maestro-agent-call-home", got)
	}
}

// TestCallHomeTunnelConnConcurrentUseIsRaceFree is a race-detector target for
// the pumps: Read, Write, and the deadline setters all touch shared state
// while the stream calls are in flight. The fixture echoes every frame back,
// and every iteration arms a real deadline so a worker that loses the race
// for echoed bytes still unblocks.
func TestCallHomeTunnelConnConcurrentUseIsRaceFree(t *testing.T) {
	fixture := newTunnelConnFixture(t)
	stop := make(chan struct{})

	var echo sync.WaitGroup
	echo.Add(1)
	go func() {
		defer echo.Done()
		for {
			select {
			case message := <-fixture.stream.sent:
				if data := message.GetData(); data != nil {
					select {
					case fixture.stream.received <- dataTunnelMessage(data.GetData()):
					case <-stop:
						return
					}
				}
			case <-stop:
				return
			}
		}
	}()

	var workers sync.WaitGroup
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				// Errors are expected and ignored: concurrent readers race for
				// the echoed bytes and deadlines fire by design. The assertion
				// is that none of this races or wedges.
				_ = fixture.conn.SetDeadline(time.Now().Add(50 * time.Millisecond))
				_, _ = fixture.conn.Write([]byte("ping"))
				_, _ = fixture.conn.Read(make([]byte, 8))
			}
		}()
	}

	time.AfterFunc(250*time.Millisecond, func() { close(stop) })
	finished := make(chan struct{})
	go func() {
		workers.Wait()
		echo.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(tunnelTestWait):
		t.Fatal("concurrent workers did not finish; a Read or Write is wedged")
	}

	if err := fixture.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}
