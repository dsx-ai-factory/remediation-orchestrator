// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tunnelconn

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
)

// testWait is long enough that a correct implementation never trips it on a
// busy CI machine, and is only ever hit when a wakeup is genuinely lost.
const testWait = 5 * time.Second

const (
	testNetwork = "test-tunnel"
	testLocal   = "local"
	testTarget  = "127.0.0.1:22"
)

// recvResult is one Recv outcome queued on the fake: a frame or a terminal
// error such as io.EOF.
type recvResult struct {
	frame []byte
	err   error
}

// sentOp is one Send or CloseSend the Conn put on the fake stream.
type sentOp struct {
	frame     []byte
	closeSend bool
}

// fakeStream stands in for a transport. Its context models stream death:
// cancelling it fails every Recv and Send the way a dead gRPC stream does.
type fakeStream struct {
	ctx        context.Context
	received   chan recvResult
	sent       chan sentOp
	closeCalls atomic.Int32
	cancel     context.CancelFunc
}

func newFakeStream(t *testing.T) *fakeStream {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	return &fakeStream{
		ctx:      ctx,
		cancel:   cancel,
		received: make(chan recvResult, 8),
		sent:     make(chan sentOp, 8),
	}
}

func (s *fakeStream) Recv() ([]byte, error) {
	select {
	case result := <-s.received:
		return result.frame, result.err
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
}

func (s *fakeStream) Send(frame []byte) error {
	return s.put(sentOp{frame: frame})
}

func (s *fakeStream) CloseSend() error {
	return s.put(sentOp{closeSend: true})
}

func (s *fakeStream) put(op sentOp) error {
	// A real gRPC stream fails every Send once its context is done. Checking
	// first keeps that deterministic when the buffer still has room.
	if err := s.ctx.Err(); err != nil {
		return err
	}
	select {
	case s.sent <- op:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *fakeStream) Close() {
	s.closeCalls.Add(1)
	s.cancel()
}

func (s *fakeStream) queueFrame(frame []byte) { s.received <- recvResult{frame: frame} }
func (s *fakeStream) queueErr(err error)      { s.received <- recvResult{err: err} }

type fixture struct {
	conn   *Conn
	stream *fakeStream
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	stream := newFakeStream(t)
	conn := New(stream, Addr{Net: testNetwork, Label: testLocal}, Addr{Net: testNetwork, Label: testTarget})
	t.Cleanup(func() { _ = conn.Close() })
	return &fixture{conn: conn, stream: stream}
}

func (f *fixture) awaitSent(t *testing.T) sentOp {
	t.Helper()
	select {
	case op := <-f.stream.sent:
		return op
	case <-time.After(testWait):
		t.Fatal("conn sent nothing")
		return sentOp{}
	}
}

func (f *fixture) expectNothingSent(t *testing.T, context string) {
	t.Helper()
	select {
	case op := <-f.stream.sent:
		t.Fatalf("%s: unexpected op on the wire: %+v", context, op)
	default:
	}
}

// TestWriteChunksAndCopiesPayload covers the frame size cap and the copy that
// protects the caller's buffer, which a transport may still reference after
// Send returns.
func TestWriteChunksAndCopiesPayload(t *testing.T) {
	f := newFixture(t)
	payload := make([]byte, ChunkSize+1000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}

	n, err := f.conn.Write(payload)
	if err != nil || n != len(payload) {
		t.Fatalf("Write() = %d, %v, want %d, nil", n, err, len(payload))
	}

	first := f.awaitSent(t).frame
	second := f.awaitSent(t).frame
	if len(first) != ChunkSize || len(second) != 1000 {
		t.Fatalf("frame sizes = %d, %d, want %d, 1000", len(first), len(second), ChunkSize)
	}
	if !bytes.Equal(append(append([]byte{}, first...), second...), payload) {
		t.Fatal("reassembled frames do not match the written payload")
	}

	payload[0] ^= 0xff
	if first[0] == payload[0] {
		t.Fatal("sent frame aliases the caller's buffer")
	}
}

// TestWriteSendsWholeFramesOnChunkBoundary covers the chunk loop at an exact
// multiple of the frame cap, where an off-by-one would append a trailing empty
// frame that the peer would relay as a stray zero-byte write.
func TestWriteSendsWholeFramesOnChunkBoundary(t *testing.T) {
	f := newFixture(t)
	payload := make([]byte, 2*ChunkSize)

	if n, err := f.conn.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("Write() = %d, %v, want %d, nil", n, err, len(payload))
	}
	for i := range 2 {
		if got := len(f.awaitSent(t).frame); got != ChunkSize {
			t.Fatalf("frame %d size = %d, want %d", i, got, ChunkSize)
		}
	}
	f.expectNothingSent(t, "exact chunk multiple")
}

// TestWriteEmptyPayloadSendsNothing covers the net.Conn contract for a
// zero-length write, which must not put an empty data frame on the wire.
func TestWriteEmptyPayloadSendsNothing(t *testing.T) {
	f := newFixture(t)

	if n, err := f.conn.Write(nil); err != nil || n != 0 {
		t.Fatalf("Write(nil) = %d, %v, want 0, nil", n, err)
	}
	f.expectNothingSent(t, "empty Write()")
}

// TestReadSkipsEmptyFrame covers the loop in Read that keeps waiting while
// pending is empty. io.Reader treats a (0, nil) return as a no-op that
// callers may retry forever, and io.ReadFull turns a run of them into
// io.ErrNoProgress.
func TestReadSkipsEmptyFrame(t *testing.T) {
	f := newFixture(t)
	f.stream.queueFrame(nil)
	f.stream.queueFrame([]byte("real"))

	buffer := make([]byte, 4)
	n, err := f.conn.Read(buffer)
	if err != nil {
		t.Fatalf("Read() across an empty frame error = %v", err)
	}
	if n == 0 {
		t.Fatal("Read() returned 0, nil for an empty frame, want it to wait for data")
	}
	if string(buffer[:n]) != "real" {
		t.Fatalf("Read() = %q, want real", buffer[:n])
	}
}

// TestReadSplitsFrameAcrossShortReads covers pending: a frame larger than the
// caller's buffer must be handed out in order across reads, and the peer's
// half-close must only surface once the data is drained.
func TestReadSplitsFrameAcrossShortReads(t *testing.T) {
	f := newFixture(t)
	f.stream.queueFrame([]byte("hello world"))
	f.stream.queueErr(io.EOF)

	buffer := make([]byte, 5)
	if n, err := f.conn.Read(buffer); err != nil || string(buffer[:n]) != "hello" {
		t.Fatalf("first Read() = %q, %v, want hello", buffer[:n], err)
	}
	buffer = make([]byte, 16)
	if n, err := f.conn.Read(buffer); err != nil || string(buffer[:n]) != " world" {
		t.Fatalf("second Read() = %q, %v, want \" world\"", buffer[:n], err)
	}
	if _, err := f.conn.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() after peer half-close error = %v, want io.EOF", err)
	}
	if _, err := f.conn.Read(buffer); !errors.Is(err, io.EOF) {
		t.Fatalf("repeated Read() after EOF error = %v, want io.EOF", err)
	}
}

// TestReadDeadlineLeavesConnUsable is the behaviour SSH keepalives depend on:
// a read that times out must not consume a frame or poison the stream.
func TestReadDeadlineLeavesConnUsable(t *testing.T) {
	f := newFixture(t)

	if err := f.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	if _, err := f.conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
	}

	if err := f.conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("SetReadDeadline(zero) error = %v", err)
	}
	f.stream.queueFrame([]byte("pong"))
	reply := make([]byte, 4)
	if _, err := io.ReadFull(f.conn, reply); err != nil || string(reply) != "pong" {
		t.Fatalf("ReadFull() after read timeout = %q, %v, want pong", reply, err)
	}
}

// TestReadDeadlineSetWhileBlocked covers the net.Conn contract that
// SetReadDeadline interrupts a Read that is already parked.
func TestReadDeadlineSetWhileBlocked(t *testing.T) {
	f := newFixture(t)

	reading := make(chan struct{})
	readErrors := make(chan error, 1)
	go func() {
		close(reading)
		_, err := f.conn.Read(make([]byte, 1))
		readErrors <- err
	}()
	<-reading

	if err := f.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	select {
	case err := <-readErrors:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
		}
	case <-time.After(testWait):
		t.Fatal("Read() blocked before SetReadDeadline was never interrupted")
	}
}

// TestPastDeadlineFailsFast covers the fast path where the deadline is already
// in the past on entry, so neither call touches the pumps and nothing reaches
// the peer.
func TestPastDeadlineFailsFast(t *testing.T) {
	f := newFixture(t)

	if err := f.conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("SetDeadline() error = %v", err)
	}
	if _, err := f.conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
	}
	if _, err := f.conn.Write([]byte("ping")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Write() error = %v, want os.ErrDeadlineExceeded", err)
	}
	f.expectNothingSent(t, "expired Write()")
}

// TestWriteDeadlineLeavesConnUsable pairs with the read case: a write deadline
// that never fires must not disturb the write it guards, and clearing it must
// leave the send path working.
func TestWriteDeadlineLeavesConnUsable(t *testing.T) {
	f := newFixture(t)

	if err := f.conn.SetWriteDeadline(time.Now().Add(testWait)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	if _, err := f.conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := f.conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("SetWriteDeadline(zero) error = %v", err)
	}
	if _, err := f.conn.Write([]byte("pong")); err != nil {
		t.Fatalf("Write() after clearing deadline error = %v", err)
	}

	first := string(f.awaitSent(t).frame)
	second := string(f.awaitSent(t).frame)
	if first != "ping" || second != "pong" {
		t.Fatalf("sent frames = %q, %q, want ping, pong", first, second)
	}
}

// TestWriteDeadlineInterruptsBlockedWrite covers a Write parked in the send
// pump. The fake stream's send buffer fills and nothing drains it, so only the
// deadline can end the Write.
func TestWriteDeadlineInterruptsBlockedWrite(t *testing.T) {
	f := newFixture(t)
	bufferedFrames := cap(f.stream.sent)
	payload := make([]byte, (bufferedFrames+4)*ChunkSize)

	if err := f.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	type writeResult struct {
		n   int
		err error
	}
	results := make(chan writeResult, 1)
	go func() {
		n, err := f.conn.Write(payload)
		results <- writeResult{n: n, err: err}
	}()

	select {
	case result := <-results:
		if !errors.Is(result.err, os.ErrDeadlineExceeded) {
			t.Fatalf("Write() error = %v, want os.ErrDeadlineExceeded", result.err)
		}
		// Exactly the buffered frames land before the next Send parks.
		if want := bufferedFrames * ChunkSize; result.n != want {
			t.Fatalf("Write() n = %d, want %d", result.n, want)
		}
	case <-time.After(testWait):
		t.Fatal("Write() blocked on a full stream was never interrupted by its deadline")
	}
}

// TestCloseReleasesBlockedRead covers a Read parked when the conn is closed,
// which must report net.ErrClosed rather than hang, and every later call must
// fail the same way.
func TestCloseReleasesBlockedRead(t *testing.T) {
	f := newFixture(t)

	reading := make(chan struct{})
	readErrors := make(chan error, 1)
	go func() {
		close(reading)
		_, err := f.conn.Read(make([]byte, 1))
		readErrors <- err
	}()
	<-reading

	if err := f.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case err := <-readErrors:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("parked Read() error = %v, want net.ErrClosed", err)
		}
	case <-time.After(testWait):
		t.Fatal("Read() parked at Close was never released")
	}

	if _, err := f.conn.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Read() after Close error = %v, want net.ErrClosed", err)
	}
	if _, err := f.conn.Write([]byte("ping")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Write() after Close error = %v, want net.ErrClosed", err)
	}
	if err := f.conn.CloseWrite(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("CloseWrite() after Close error = %v, want net.ErrClosed", err)
	}
}

// parkSendPump leaves the send pump blocked inside Send with a full stream
// buffer, so a later submit cannot hand off its request. The write deadline is
// what makes this deterministic: Write only reports os.ErrDeadlineExceeded
// once the pump has stopped draining c.send.
func parkSendPump(t *testing.T, f *fixture) {
	t.Helper()
	payload := make([]byte, (cap(f.stream.sent)+4)*ChunkSize)
	if err := f.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	if _, err := f.conn.Write(payload); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("setup Write() error = %v, want os.ErrDeadlineExceeded", err)
	}
	if err := f.conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("SetWriteDeadline(zero) error = %v", err)
	}
}

// TestTimedOutWriteStillDeliversAbandonedFrame covers a Write that times out
// after the pump has taken its frame. The Write reports no bytes, but the pump
// still completes that Send, so the frame reaches the wire and a later Write is
// ordered behind it, the way a TCP write that times out still delivers whatever
// the kernel accepted.
func TestTimedOutWriteStillDeliversAbandonedFrame(t *testing.T) {
	f := newFixture(t)
	parkSendPump(t, f)

	// Free one slot so the parked Send completes, leaving the buffer full again
	// so the next Send must park.
	f.awaitSent(t)
	if err := f.conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	if n, err := f.conn.Write([]byte("ping")); !errors.Is(err, os.ErrDeadlineExceeded) || n != 0 {
		t.Fatalf("Write() into a full stream = %d, %v; want 0, os.ErrDeadlineExceeded", n, err)
	}
	if err := f.conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("SetWriteDeadline(zero) error = %v", err)
	}

	for range cap(f.stream.sent) {
		f.awaitSent(t)
	}
	if got := string(f.awaitSent(t).frame); got != "ping" {
		t.Fatalf("frame the timed-out Write abandoned = %q, want ping", got)
	}
	if _, err := f.conn.Write([]byte("pong")); err != nil {
		t.Fatalf("Write() after the backlog drained error = %v", err)
	}
	if got := string(f.awaitSent(t).frame); got != "pong" {
		t.Fatalf("final frame = %q, want pong", got)
	}
}

// TestCloseReleasesPendingSend pins the net.Conn rule that a local Close
// outranks whatever the transport reported, on the send path that Write and
// CloseWrite share.
//
// It drives submit directly because the public entry points cannot reach this
// state on demand: Write and CloseWrite both check isClosed on entry, so a
// racing Close is usually observed there and the parked case is never
// exercised. submit with a nil timeout is what CloseWrite passes, leaving
// c.closed as the only arm that can release it once the pump stops draining.
func TestCloseReleasesPendingSend(t *testing.T) {
	f := newFixture(t)
	parkSendPump(t, f)

	submitErrors := make(chan error, 1)
	go func() {
		submitErrors <- f.conn.submit(sendRequest{halfClose: true}, nil)
	}()

	if err := f.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case err := <-submitErrors:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("submit() interrupted by Close error = %v, want net.ErrClosed", err)
		}
	case <-time.After(testWait):
		t.Fatal("submit() parked on the send pump was never released by Close")
	}
}

// TestCloseWriteAfterCloseReportsErrClosed is the public-API half: once the
// caller has closed the conn, the half-close reports net.ErrClosed rather
// than the stream error that Close provoked.
func TestCloseWriteAfterCloseReportsErrClosed(t *testing.T) {
	f := newFixture(t)
	parkSendPump(t, f)

	if err := f.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	closeWriteErrors := make(chan error, 1)
	go func() { closeWriteErrors <- f.conn.CloseWrite() }()
	select {
	case err := <-closeWriteErrors:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("CloseWrite() after Close error = %v, want net.ErrClosed", err)
		}
	case <-time.After(testWait):
		t.Fatal("CloseWrite() after Close parked on the send pump")
	}
}

// TestCloseStopsBothPumps documents the Stream.Close contract: Close alone
// cannot wake the receive pump, which is parked in Recv, so a transport whose
// Close fails to end the stream leaks a goroutine per tunnel.
func TestCloseStopsBothPumps(t *testing.T) {
	f := newFixture(t)

	if err := f.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case <-f.conn.sendDone:
	case <-time.After(testWait):
		t.Fatal("send pump did not exit after Close")
	}
	select {
	case _, ok := <-f.conn.recv:
		if ok {
			t.Fatal("receive pump delivered a frame after Close")
		}
	case <-time.After(testWait):
		t.Fatal("receive pump did not exit after Close; Stream.Close must end the stream")
	}
}

// TestWriteReportsBytesAcceptedBeforeStreamFailure covers the partial-write
// accounting a caller needs when the transport dies mid-payload. net.TCPConn
// reports both the bytes the kernel accepted and the error, and a Write
// spanning several frames must do the same.
func TestWriteReportsBytesAcceptedBeforeStreamFailure(t *testing.T) {
	f := newFixture(t)
	payload := make([]byte, (cap(f.stream.sent)+4)*ChunkSize)

	// Kill the stream once the peer has seen the first frame, so the failure
	// lands partway through the payload rather than before it starts.
	go func() {
		<-f.stream.sent
		f.stream.cancel()
	}()

	n, err := f.conn.Write(payload)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Write() error = %v, want context.Canceled from the dead stream", err)
	}
	if n == 0 || n >= len(payload) {
		t.Fatalf("Write() n = %d, want a partial count in (0, %d)", n, len(payload))
	}
	if n%ChunkSize != 0 {
		t.Fatalf("Write() n = %d, want a whole number of %d-byte frames", n, ChunkSize)
	}
}

// TestCloseIsIdempotent covers the double-Close path, which closes a shared
// channel and would otherwise panic, and proves the stream is released exactly
// once so a transport is not torn down twice.
func TestCloseIsIdempotent(t *testing.T) {
	f := newFixture(t)

	if err := f.conn.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := f.conn.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	select {
	case <-f.conn.Done():
	default:
		t.Fatal("Done() is open after Close")
	}
	if got := f.stream.closeCalls.Load(); got != 1 {
		t.Fatalf("Stream.Close called %d times, want 1", got)
	}
}

// TestWriteAfterHalfCloseIsRejected covers the half-close boundary. The peer
// has already forwarded a FIN to the target, so a data frame arriving
// afterwards would be written to a closed socket; net.TCPConn rejects the
// equivalent Write with EPIPE and delivers nothing to the peer.
func TestWriteAfterHalfCloseIsRejected(t *testing.T) {
	f := newFixture(t)

	if _, err := f.conn.Write([]byte("before")); err != nil {
		t.Fatalf("Write() before CloseWrite error = %v", err)
	}
	if err := f.conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}

	n, err := f.conn.Write([]byte("after"))
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Write() after CloseWrite error = %v, want io.ErrClosedPipe", err)
	}
	if n != 0 {
		t.Fatalf("Write() after CloseWrite n = %d, want 0", n)
	}

	if got := string(f.awaitSent(t).frame); got != "before" {
		t.Fatalf("first op = %q, want before", got)
	}
	if !f.awaitSent(t).closeSend {
		t.Fatal("second op is not the half-close")
	}
	f.expectNothingSent(t, "after half-close")
}

// TestCloseWriteIsIdempotent matches net.TCPConn, where repeated CloseWrite
// calls succeed without reshutting the send side. A second CloseSend on a gRPC
// stream would be a protocol error.
func TestCloseWriteIsIdempotent(t *testing.T) {
	f := newFixture(t)

	if err := f.conn.CloseWrite(); err != nil {
		t.Fatalf("first CloseWrite() error = %v", err)
	}
	if err := f.conn.CloseWrite(); err != nil {
		t.Fatalf("second CloseWrite() error = %v", err)
	}

	if !f.awaitSent(t).closeSend {
		t.Fatal("CloseWrite() did not call CloseSend")
	}
	f.expectNothingSent(t, "second CloseWrite()")
}

// TestReadSurvivesLocalHalfClose is the SSH shape: having sent EOF, the caller
// still drains whatever the target is replying. Like net.TCPConn, a local
// CloseWrite must leave the read side untouched.
func TestReadSurvivesLocalHalfClose(t *testing.T) {
	f := newFixture(t)

	if err := f.conn.CloseWrite(); err != nil {
		t.Fatalf("CloseWrite() error = %v", err)
	}
	f.stream.queueFrame([]byte("still talking"))

	buffer := make([]byte, len("still talking"))
	if _, err := io.ReadFull(f.conn, buffer); err != nil {
		t.Fatalf("ReadFull() after local half-close error = %v", err)
	}
	if string(buffer) != "still talking" {
		t.Fatalf("read %q, want \"still talking\"", buffer)
	}
}

// TestStreamFailureSurfacesFromEveryCall covers transport death without a
// local Close: the receive pump's error must reach Read, the send pump's error
// must reach Write, and CloseWrite, which passes no deadline, must escape via
// the stopped send pump instead of parking forever.
func TestStreamFailureSurfacesFromEveryCall(t *testing.T) {
	f := newFixture(t)
	f.stream.cancel()

	if _, err := f.conn.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Read() error = %v, want context.Canceled from the dead stream", err)
	}
	if _, err := f.conn.Write([]byte("ping")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write() error = %v, want context.Canceled from the dead stream", err)
	}

	closeWriteErrors := make(chan error, 1)
	go func() { closeWriteErrors <- f.conn.CloseWrite() }()
	select {
	case err := <-closeWriteErrors:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("CloseWrite() error = %v, want context.Canceled from the dead stream", err)
		}
	case <-time.After(testWait):
		t.Fatal("CloseWrite() parked on the stopped send pump")
	}
	if got := f.stream.closeCalls.Load(); got != 0 {
		t.Fatalf("Stream.Close called %d times before Close, want 0", got)
	}
}

// TestReadSurfacesStreamErrorAfterData covers the transport reporting a
// failure mid-session: buffered data is still delivered and the error follows
// it. recvErr is latched, so a caller that retries keeps seeing the same
// error rather than a generic failure once the pump has gone.
func TestReadSurfacesStreamErrorAfterData(t *testing.T) {
	f := newFixture(t)
	streamErr := errors.New("upstream reset")
	f.stream.queueFrame([]byte("partial"))
	f.stream.queueErr(streamErr)

	buffer := make([]byte, 7)
	if _, err := io.ReadFull(f.conn, buffer); err != nil || string(buffer) != "partial" {
		t.Fatalf("ReadFull() = %q, %v, want partial", buffer, err)
	}
	if _, err := f.conn.Read(buffer); !errors.Is(err, streamErr) {
		t.Fatalf("Read() error = %v, want the stream error", err)
	}
	if _, err := f.conn.Read(buffer); !errors.Is(err, streamErr) {
		t.Fatalf("repeated Read() error = %v, want the same stream error", err)
	}
}

// TestAddrs covers the net.Addr surface, which SSH includes in host key
// errors and audit output.
func TestAddrs(t *testing.T) {
	f := newFixture(t)

	if got := f.conn.RemoteAddr().String(); got != testTarget {
		t.Fatalf("RemoteAddr() = %q, want %q", got, testTarget)
	}
	if got := f.conn.LocalAddr().String(); got != testLocal {
		t.Fatalf("LocalAddr() = %q, want %q", got, testLocal)
	}
	if got := f.conn.RemoteAddr().Network(); got != testNetwork {
		t.Fatalf("Network() = %q, want %q", got, testNetwork)
	}
}

// TestConcurrentUseIsRaceFree is a race-detector target for the pumps: Read,
// Write, and the deadline setters all touch shared state while the stream
// calls are in flight. The fixture echoes every frame back, and every
// iteration arms a real deadline so a worker that loses the race for echoed
// bytes still unblocks.
func TestConcurrentUseIsRaceFree(t *testing.T) {
	f := newFixture(t)
	stop := make(chan struct{})

	var echo sync.WaitGroup
	echo.Add(1)
	go func() {
		defer echo.Done()
		for {
			select {
			case op := <-f.stream.sent:
				if op.closeSend {
					continue
				}
				select {
				case f.stream.received <- recvResult{frame: op.frame}:
				case <-stop:
					return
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
				_ = f.conn.SetDeadline(time.Now().Add(50 * time.Millisecond))
				_, _ = f.conn.Write([]byte("ping"))
				_, _ = f.conn.Read(make([]byte, 8))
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
	case <-time.After(testWait):
		t.Fatal("concurrent workers did not finish; a Read or Write is wedged")
	}

	if err := f.conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}
