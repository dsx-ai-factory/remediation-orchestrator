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
	"sync"
	"testing"
	"time"
)

// deadlineWait is long enough that a correct implementation never trips it on
// a busy CI machine, and is only ever hit when a wakeup is genuinely lost.
const deadlineWait = 5 * time.Second

// TestDeadlineTimerZeroValueAcceptsPastDeadline covers the zero value, which is
// how TunnelConn embeds it: the first call can be a past deadline, so the
// timer must not close a channel it never created.
func TestDeadlineTimerZeroValueAcceptsPastDeadline(t *testing.T) {
	var dt DeadlineTimer
	dt.set(time.Now().Add(-time.Second))

	if !dt.exceeded() {
		t.Fatal("exceeded() = false immediately after a past deadline, want true")
	}
	if !isClosedChan(dt.wait()) {
		t.Fatal("wait() channel is open after a past deadline, want closed")
	}
}

// TestDeadlineTimerRepeatedPastDeadlines covers back-to-back expired
// deadlines, which x/crypto/ssh produces on teardown; the channel is already
// closed and must not be closed twice.
func TestDeadlineTimerRepeatedPastDeadlines(t *testing.T) {
	var dt DeadlineTimer
	past := time.Now().Add(-time.Second)
	dt.set(past)
	dt.set(past)
	dt.set(time.Now().Add(-time.Hour))

	if !dt.exceeded() {
		t.Fatal("exceeded() = false after repeated past deadlines, want true")
	}
}

// TestDeadlineTimerClearingRearmsAfterExpiry proves a fired deadline is fully
// reset by a zero time, so a connection stays usable after a timeout.
func TestDeadlineTimerClearingRearmsAfterExpiry(t *testing.T) {
	var dt DeadlineTimer
	dt.set(time.Now().Add(-time.Second))
	dt.set(time.Time{})

	if dt.exceeded() {
		t.Fatal("exceeded() = true after clearing the deadline, want false")
	}
	if isClosedChan(dt.wait()) {
		t.Fatal("wait() channel is closed after clearing the deadline, want open")
	}
}

// TestDeadlineTimerWakesWaiterSetAfterBlocking covers the net.Conn requirement
// that a deadline set after a caller is already blocked still interrupts it.
// The waiter holds the channel it saw when it blocked, so extending or setting
// a deadline must not strand it on a replaced channel.
func TestDeadlineTimerWakesWaiterSetAfterBlocking(t *testing.T) {
	var dt DeadlineTimer
	waiting := dt.wait()

	woken := make(chan struct{})
	go func() {
		<-waiting
		close(woken)
	}()

	dt.set(time.Now().Add(10 * time.Millisecond))
	select {
	case <-woken:
	case <-time.After(deadlineWait):
		t.Fatal("waiter blocked before the deadline was set was never woken")
	}
}

// TestDeadlineTimerWakesWaiterAcrossExtension covers extending a live deadline
// while a caller is parked: the waiter must fire at the new deadline rather
// than be abandoned on a stale channel.
func TestDeadlineTimerWakesWaiterAcrossExtension(t *testing.T) {
	var dt DeadlineTimer
	dt.set(time.Now().Add(time.Hour))
	waiting := dt.wait()

	woken := make(chan struct{})
	go func() {
		<-waiting
		close(woken)
	}()

	dt.set(time.Now().Add(10 * time.Millisecond))
	select {
	case <-woken:
	case <-time.After(deadlineWait):
		t.Fatal("waiter blocked across a deadline change was never woken")
	}
}

// TestDeadlineTimerConcurrentSetAndWait is a race-detector target for the
// mutex covering the timer, the channel, and the fired-timer handoff.
func TestDeadlineTimerConcurrentSetAndWait(t *testing.T) {
	var dt DeadlineTimer
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 2000; i++ {
			dt.set(time.Now().Add(time.Duration(i%3) * time.Microsecond))
		}
	}()
	for i := 0; i < 2000; i++ {
		_ = dt.exceeded()
		_ = dt.wait()
	}
	<-done
	dt.set(time.Time{})
}

// TestTunnelConnReadDeadlineLeavesConnUsable is the behaviour SSH keepalives
// depend on: a read that times out must not consume a frame or poison the
// stream, so clearing the deadline lets the same connection keep working.
func TestTunnelConnReadDeadlineLeavesConnUsable(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	// The echo server is silent until written to, so this read can only end at
	// the deadline.
	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
	}

	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("SetReadDeadline(zero) error = %v", err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() after read timeout error = %v", err)
	}
	reply := make([]byte, len("ping"))
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("ReadFull() after read timeout error = %v", err)
	}
	if string(reply) != "ping" {
		t.Fatalf("reply = %q, want %q", reply, "ping")
	}
}

// TestTunnelConnReadDeadlineSetWhileBlocked covers the net.Conn contract that
// SetReadDeadline interrupts a Read that is already parked.
func TestTunnelConnReadDeadlineSetWhileBlocked(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	reading := make(chan struct{})
	readErrors := make(chan error, 1)
	go func() {
		close(reading)
		_, readErr := conn.Read(make([]byte, 1))
		readErrors <- readErr
	}()
	<-reading

	if err := conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("SetReadDeadline() error = %v", err)
	}
	select {
	case readErr := <-readErrors:
		if !errors.Is(readErr, os.ErrDeadlineExceeded) {
			t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", readErr)
		}
	case <-time.After(deadlineWait):
		t.Fatal("Read() blocked before SetReadDeadline was never interrupted")
	}
}

// TestTunnelConnReadPastDeadlineDoesNotBlock covers the fast path where the
// deadline is already in the past when Read is entered.
func TestTunnelConnReadPastDeadlineDoesNotBlock(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("SetDeadline() error = %v", err)
	}
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Read() error = %v, want os.ErrDeadlineExceeded", err)
	}
	if _, err := conn.Write([]byte("ping")); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Write() error = %v, want os.ErrDeadlineExceeded", err)
	}
}

// TestTunnelConnReadAfterCloseReturnsErrClosed covers a Read already parked
// when the tunnel is closed, which must report net.ErrClosed rather than hang.
func TestTunnelConnReadAfterCloseReturnsErrClosed(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}

	reading := make(chan struct{})
	readErrors := make(chan error, 1)
	go func() {
		close(reading)
		_, readErr := conn.Read(make([]byte, 1))
		readErrors <- readErr
	}()
	<-reading

	if err := conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case readErr := <-readErrors:
		if !errors.Is(readErr, net.ErrClosed) {
			t.Fatalf("Read() parked at Close error = %v, want net.ErrClosed", readErr)
		}
	case <-time.After(deadlineWait):
		t.Fatal("Read() blocked at Close was never released")
	}

	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Read() after Close error = %v, want net.ErrClosed", err)
	}
	if _, err := conn.Write([]byte("ping")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Write() after Close error = %v, want net.ErrClosed", err)
	}
}

// TestTunnelConnCloseIsIdempotent covers the double-Close path, which closes a
// shared channel and would otherwise panic. io.Closer callers and deferred
// Closes make this routine.
func TestTunnelConnCloseIsIdempotent(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
}

// TestTunnelConnWriteDeadlineLeavesConnUsable pairs with the read case: a
// write deadline that never fires must not disturb a subsequent write, and the
// send path must survive a cleared deadline.
func TestTunnelConnWriteDeadlineLeavesConnUsable(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	if err := conn.SetWriteDeadline(time.Now().Add(deadlineWait)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if err := conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("SetWriteDeadline(zero) error = %v", err)
	}
	if _, err := conn.Write([]byte("pong")); err != nil {
		t.Fatalf("Write() after clearing deadline error = %v", err)
	}

	reply := make([]byte, len("pingpong"))
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}
	if string(reply) != "pingpong" {
		t.Fatalf("reply = %q, want %q", reply, "pingpong")
	}
}

// TestDeadlineTimerRearmsAfterTimerFired covers the branch in set where
// timer.Stop() reports the timer already fired, so set must drain the closed
// channel and install a fresh one instead of reusing it.
func TestDeadlineTimerRearmsAfterTimerFired(t *testing.T) {
	var dt DeadlineTimer
	dt.set(time.Now().Add(time.Millisecond))
	// Waiting for the close is what makes the Stop()==false branch
	// deterministic; a sleep would only make it likely.
	<-dt.wait()

	dt.set(time.Now().Add(time.Hour))
	if dt.exceeded() {
		t.Fatal("exceeded() = true after re-arming a fired timer, want false")
	}

	woken := make(chan struct{})
	waiting := dt.wait()
	go func() {
		<-waiting
		close(woken)
	}()
	dt.set(time.Now().Add(10 * time.Millisecond))
	select {
	case <-woken:
	case <-time.After(deadlineWait):
		t.Fatal("re-armed timer never fired")
	}
}

// TestDeadlineTimerClearBeforeExpiryCancelsTimer proves a pending timer is
// stopped rather than left to close the channel behind a caller's back, which
// would make a later Read fail with a deadline that no longer exists.
func TestDeadlineTimerClearBeforeExpiryCancelsTimer(t *testing.T) {
	var dt DeadlineTimer
	dt.set(time.Now().Add(20 * time.Millisecond))
	waiting := dt.wait()
	dt.set(time.Time{})

	select {
	case <-waiting:
		t.Fatal("cleared deadline still closed the channel it was waiting on")
	case <-time.After(100 * time.Millisecond):
	}
	if dt.exceeded() {
		t.Fatal("exceeded() = true after clearing a pending deadline, want false")
	}
}

// TestDeadlineTimerNoDeadlineNeverExpires covers the zero value and an
// explicitly cleared timer, which must both report an open channel forever.
func TestDeadlineTimerNoDeadlineNeverExpires(t *testing.T) {
	var dt DeadlineTimer
	if dt.exceeded() {
		t.Fatal("zero value exceeded() = true, want false")
	}
	dt.set(time.Time{})
	if dt.exceeded() {
		t.Fatal("exceeded() = true after an explicit zero deadline, want false")
	}
	select {
	case <-dt.wait():
		t.Fatal("wait() channel closed with no deadline set")
	case <-time.After(50 * time.Millisecond):
	}
}

// TestTunnelConnReadReportsUpstreamEOF covers the receive pump's error
// handoff: the pump stores recvErr and closes recv, and Read must surface that
// reason rather than a generic failure.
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

// TestTunnelConnWriteAfterHalfCloseIsRejected covers the half-close boundary.
// The Agent has already forwarded a FIN to the target, so a data frame arriving
// afterwards would be written to a closed socket; net.TCPConn rejects the
// equivalent Write with EPIPE and delivers nothing to the peer.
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

	n, err := conn.Write([]byte("after"))
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("Write() after CloseWrite error = %v, want io.ErrClosedPipe", err)
	}
	if n != 0 {
		t.Fatalf("Write() after CloseWrite n = %d, want 0", n)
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

// TestTunnelConnCloseWriteIsIdempotent matches net.TCPConn, where repeated
// CloseWrite calls succeed without reshutting the send side. A second
// CloseSend on a gRPC stream would be a protocol error.
func TestTunnelConnCloseWriteIsIdempotent(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	defer conn.Close()

	if err := conn.CloseWrite(); err != nil {
		t.Fatalf("first CloseWrite() error = %v", err)
	}
	if err := conn.CloseWrite(); err != nil {
		t.Fatalf("second CloseWrite() error = %v", err)
	}
}

// TestTunnelConnCloseWriteAfterCloseFails covers CloseWrite reaching a dead
// send pump. CloseWrite passes no deadline, so without the sendDone escape it
// would park on the pump forever.
func TestTunnelConnCloseWriteAfterCloseFails(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	closeWriteErrors := make(chan error, 1)
	go func() { closeWriteErrors <- conn.CloseWrite() }()
	select {
	case closeWriteErr := <-closeWriteErrors:
		if !errors.Is(closeWriteErr, net.ErrClosed) {
			t.Fatalf("CloseWrite() after Close error = %v, want net.ErrClosed", closeWriteErr)
		}
	case <-time.After(deadlineWait):
		t.Fatal("CloseWrite() after Close blocked on the stopped send pump")
	}
}

// TestTunnelConnCloseReleasesPendingSend pins the net.Conn rule that a local
// Close outranks whatever the transport reported, on the send path that Write
// and CloseWrite share.
//
// It drives submit directly because the public entry points cannot reach this
// state on demand: Write and CloseWrite both check isClosed on entry, so a
// racing Close is usually observed there and the parked case is never
// exercised. submit with a nil timeout is what CloseWrite passes, leaving
// c.closed as the only arm that can release it once the pump stops draining.
func TestTunnelConnCloseReleasesPendingSend(t *testing.T) {
	accepted := make(chan net.Conn, 1)
	upstream := startCapturingServer(t, accepted)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}
	serverConn := <-accepted
	defer serverConn.Close()

	// The capturing server never reads, so this fills the window and leaves the
	// send pump parked in SendMsg. The deadline is what makes that deterministic.
	if err := conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond)); err != nil {
		t.Fatalf("SetWriteDeadline() error = %v", err)
	}
	if _, err := conn.Write(make([]byte, 64<<20)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("setup Write() error = %v, want os.ErrDeadlineExceeded", err)
	}
	if err := conn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("SetWriteDeadline(zero) error = %v", err)
	}

	submitErrors := make(chan error, 1)
	go func() { submitErrors <- conn.submit(tunnelSendRequest{halfClose: true}, nil) }()

	if err := conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case submitErr := <-submitErrors:
		if !errors.Is(submitErr, net.ErrClosed) {
			t.Fatalf("submit() interrupted by Close error = %v, want net.ErrClosed", submitErr)
		}
	case <-time.After(deadlineWait):
		t.Fatal("submit() parked on the send pump was never released by Close")
	}
}

// TestTunnelConnWriteDeadlineInterruptsBlockedWrite covers a Write parked in
// the send path. The capturing server never reads its upstream socket, so once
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
	if got := conn.RemoteAddr().Network(); got != "maestro-agent-tunnel" {
		t.Fatalf("Network() = %q, want %q", got, "maestro-agent-tunnel")
	}
}

// TestTunnelConnConcurrentUseIsRaceFree is a race-detector target for the
// pumps: Read, Write, and the deadline setters all touch shared state while
// the stream calls are in flight. Every iteration arms a real deadline, so a
// worker that loses the race for the echoed bytes still unblocks instead of
// parking on a read that no longer has data coming.
func TestTunnelConnConcurrentUseIsRaceFree(t *testing.T) {
	upstream := startEchoServer(t)
	agent := startTunnelServer(t, allowLoopback(t, upstream.Port))

	conn, err := DialTunnel(context.Background(), agent, upstream.String())
	if err != nil {
		t.Fatalf("DialTunnel() error = %v", err)
	}

	var workers sync.WaitGroup
	stop := make(chan struct{})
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
				_ = conn.SetDeadline(time.Now().Add(50 * time.Millisecond))
				_, _ = conn.Write([]byte("ping"))
				_, _ = conn.Read(make([]byte, 8))
			}
		}()
	}

	time.AfterFunc(250*time.Millisecond, func() { close(stop) })

	finished := make(chan struct{})
	go func() {
		workers.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(deadlineWait):
		t.Fatal("concurrent workers did not finish; a Read or Write is wedged")
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}
