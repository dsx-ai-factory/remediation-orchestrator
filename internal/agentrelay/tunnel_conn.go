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
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// TunnelConn is a net.Conn over an Agent tunnel stream, so callers such as
// ssh.NewClientConn can use it unchanged.
//
// A gRPC stream call cannot be abandoned midway, so Read and Write never touch
// the stream directly: dedicated pump goroutines own RecvMsg and SendMsg for
// the life of the connection and exchange frames over channels. That keeps
// gRPC's "no concurrent RecvMsg, no concurrent SendMsg" rule satisfied even
// when a deadline expires, because an expired Read or Write abandons the
// channel rather than the stream call.
type TunnelConn struct {
	stream   grpc.ClientStream
	cancel   context.CancelFunc
	isClosed atomic.Bool
	target   string

	// closed is closed exactly once by Close and unblocks both pumps and any
	// parked Read or Write.
	closed chan struct{}

	readDeadline  DeadlineTimer
	writeDeadline DeadlineTimer

	// recv carries frames from the receive pump and is closed when the pump
	// stops; recvErr is then the reason and is safe to read because the close
	// happens after the write.
	recv    chan []byte
	recvErr error

	// send carries work to the send pump, which serializes SendMsg and
	// CloseSend operations.
	send chan tunnelSendRequest
	// sendDone is closed when the send pump exits
	sendDone chan struct{}
	// sendErr stores the error that ended the send pump
	sendErr error

	readMu  sync.Mutex
	pending []byte

	writeMu sync.Mutex
	// sentHalfClose is guarded by writeMu, which Write and CloseWrite already
	// share, so the half-close is the last thing either can put on the wire.
	sentHalfClose bool
}

// tunnelSendRequest is one unit of work for the send pump: a data frame, or a
// half-close when half is set.
type tunnelSendRequest struct {
	frame     []byte
	halfClose bool
	result    chan error
}

// DialTunnel opens a tunnel through the Agent to target (host:port). It returns
// only after the Agent has connected to target. Cancel ctx or call Close to tear
// the tunnel down.
func DialTunnel(ctx context.Context, agent *grpc.ClientConn, target string) (*TunnelConn, error) {
	streamCtx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(ctx, TunnelTargetMetadataKey, target))
	stream, err := agent.NewStream(streamCtx, &tunnelStreamDesc, tunnelDialMethod, grpc.ForceCodec(rawCodec{}))
	if err != nil {
		cancel()
		return nil, fmt.Errorf("open tunnel to %s: %w", target, err)
	}
	if err := awaitConnected(stream); err != nil {
		cancel()
		return nil, fmt.Errorf("open tunnel to %s: %w", target, err)
	}
	conn := &TunnelConn{
		stream:   stream,
		cancel:   cancel,
		target:   target,
		closed:   make(chan struct{}),
		recv:     make(chan []byte),
		send:     make(chan tunnelSendRequest),
		sendDone: make(chan struct{}),
	}
	go conn.receivePump()
	go conn.sendPump()
	return conn, nil
}

// awaitConnected exists because ClientStream.Header hides RPC errors and
// returns (nil, nil) when the server fails before sending headers; only RecvMsg
// reports the real status.
func awaitConnected(stream grpc.ClientStream) error {
	header, err := stream.Header()
	if err != nil {
		return err
	}
	if values := header.Get(tunnelConnectedKey); len(values) == 1 && values[0] == tunnelConnectedValue {
		return nil
	}
	var frame []byte
	if err := stream.RecvMsg(&frame); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return errors.New("agent ended the tunnel before connecting")
}

// receivePump is the only caller of RecvMsg. It leaves each frame parked on the
// unbuffered channel until a Read takes it, so gRPC flow control backpressures
// the Agent the way a TCP receive window would.
func (c *TunnelConn) receivePump() {
	for {
		var frame []byte
		if err := c.stream.RecvMsg(&frame); err != nil {
			c.recvErr = err
			close(c.recv)
			return
		}
		select {
		case c.recv <- frame:
		case <-c.closed:
			c.recvErr = net.ErrClosed
			close(c.recv)
			return
		}
	}
}

// sendPump repeatedly tries to send frames submitted by Write()
// It can also process requests submitted by CloseWrite()
// It should be the only caller of stream.SendMsg() an stream.CloseSend()
func (c *TunnelConn) sendPump() {
	defer close(c.sendDone)
	for {
		select {
		case request := <-c.send:
			var err error
			if request.halfClose {
				err = c.stream.CloseSend()
			} else {
				err = c.stream.SendMsg(&request.frame)
			}
			request.result <- err
			if err != nil {
				// The stream is unusable after a failed send, so the pump
				// stops and sendErr fails every later Write immediately.
				c.sendErr = err
				return
			}
		case <-c.closed:
			c.sendErr = net.ErrClosed
			return
		}
	}
}

// afterClose enforces the net.Conn rule that a local Close outranks whatever
// the transport reported. net.TCPConn answers net.ErrClosed for every call once
// the socket is closed, even when the peer had already reset the connection,
// so a caller that closed the tunnel never has to interpret a stale stream
// error.
func (c *TunnelConn) afterClose(err error) error {
	if err != nil && c.isClosed.Load() {
		return net.ErrClosed
	}
	return err
}

// submit hands one request to the send pump and waits for its result. A nil
// timeout channel means the caller has no deadline. When the timeout wins, the
// frame may already be in flight; the pump still completes it, which matches
// how a TCP write that times out still delivers whatever the kernel accepted.
func (c *TunnelConn) submit(request tunnelSendRequest, timeout <-chan struct{}) error {
	request.result = make(chan error, 1)
	select {
	case c.send <- request:
	case <-c.closed:
		// CloseWrite passes no timeout, so without this arm it would park here
		// until the stream happens to die rather than failing at Close.
		return net.ErrClosed
	case <-timeout:
		return os.ErrDeadlineExceeded
	case <-c.sendDone:
		return c.afterClose(c.sendErr)
	}
	select {
	case err := <-request.result:
		return c.afterClose(err)
	case <-timeout:
		return os.ErrDeadlineExceeded
	case <-c.closed:
		return net.ErrClosed
	}
}

func (c *TunnelConn) Read(p []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()

	if c.isClosed.Load() {
		return 0, net.ErrClosed
	}

	if c.readDeadline.exceeded() {
		return 0, os.ErrDeadlineExceeded
	}

	for len(c.pending) == 0 {
		select {
		case frame, ok := <-c.recv:
			if !ok {
				return 0, c.afterClose(c.recvErr)
			}
			c.pending = frame
		case <-c.readDeadline.wait():
			return 0, os.ErrDeadlineExceeded
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *TunnelConn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.isClosed.Load() {
		return 0, net.ErrClosed
	}

	if c.sentHalfClose {
		// The Agent has already forwarded a FIN to the target, so a later frame
		// would be written to a closed socket. net.TCPConn fails the same way,
		// with EPIPE, rather than letting bytes past the half-close.
		return 0, io.ErrClosedPipe
	}

	if c.writeDeadline.exceeded() {
		return 0, os.ErrDeadlineExceeded
	}

	written := 0
	for len(p) > 0 {
		// gRPC may still hold the frame after SendMsg returns, and callers may
		// reuse p as soon as Write returns.
		frame := bytes.Clone(p[:min(len(p), tunnelChunkSize)])
		if err := c.submit(tunnelSendRequest{frame: frame}, c.writeDeadline.wait()); err != nil {
			return written, err
		}
		written += len(frame)
		p = p[len(frame):]
	}
	return written, nil
}

// CloseWrite half-closes the tunnel; the Agent forwards it as a TCP FIN to the
// target while still relaying the target's remaining output. Like
// net.TCPConn.CloseWrite it ignores the write deadline and is idempotent.
func (c *TunnelConn) CloseWrite() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.isClosed.Load() {
		return net.ErrClosed
	}
	if c.sentHalfClose {
		return nil
	}
	if err := c.submit(tunnelSendRequest{halfClose: true}, nil); err != nil {
		return err
	}
	c.sentHalfClose = true
	return nil
}

func (c *TunnelConn) Close() error {
	if c.isClosed.Swap(true) {
		return nil
	}
	close(c.closed)
	c.cancel()
	return nil
}

func (c *TunnelConn) LocalAddr() net.Addr  { return tunnelAddr("agent") }
func (c *TunnelConn) RemoteAddr() net.Addr { return tunnelAddr(c.target) }

func (c *TunnelConn) SetDeadline(deadline time.Time) error {
	c.readDeadline.set(deadline)
	c.writeDeadline.set(deadline)
	return nil
}

func (c *TunnelConn) SetReadDeadline(deadline time.Time) error {
	c.readDeadline.set(deadline)
	return nil
}

func (c *TunnelConn) SetWriteDeadline(deadline time.Time) error {
	c.writeDeadline.set(deadline)
	return nil
}

type tunnelAddr string

func (tunnelAddr) Network() string  { return "maestro-agent-tunnel" }
func (a tunnelAddr) String() string { return string(a) }

// DeadlineTimer is shared by both tunnel transports so their net.Conn deadline
// behavior cannot diverge as either transport evolves.
//
// DeadlineTimer reports deadline expiry by closing a channel, so a Read or
// Write parked in a select can be woken. The zero value has no deadline.
//
// set, wait, and exceeded take the mutex themselves and are the intended external interface.
// anything suffixed Locked assumes the caller already holds it.
type DeadlineTimer struct {
	mu      sync.Mutex // guards timer and expired
	timer   *time.Timer
	expired chan struct{}
}

// wait returns a channel that is closed once the deadline is exceeded.
// Reading expired directly is a race: set allocates it lazily and replaces it
// once it has been closed.
func (dt *DeadlineTimer) wait() <-chan struct{} {
	dt.mu.Lock()
	defer dt.mu.Unlock()
	return dt.expiredLocked()
}

// exceeded reports whether a deadline is set and has already been reached.
func (dt *DeadlineTimer) exceeded() bool {
	return isClosedChan(dt.wait())
}

// set applies a new deadline, replacing any previous one. A zero deadline
// clears it.
func (dt *DeadlineTimer) set(deadline time.Time) {
	dt.mu.Lock()
	defer dt.mu.Unlock()

	if dt.timer != nil && !dt.timer.Stop() {
		// The timer already fired. Its callback closes expired without taking
		// dt.mu, so waiting here cannot deadlock and guarantees the channel
		// state below is settled.
		<-dt.expired
	}
	dt.timer = nil

	expired := dt.expiredLocked()
	closed := isClosedChan(expired)

	switch until := time.Until(deadline); {
	case deadline.IsZero():
		if closed {
			dt.expired = make(chan struct{})
		}
	case until > 0:
		if closed {
			expired = make(chan struct{})
			dt.expired = expired
		}
		dt.timer = time.AfterFunc(until, func() { close(expired) })
	default:
		// deadline has elapsed
		if !closed {
			close(expired)
		}
	}
}

// expiredLocked allocates the channel on first use so the zero value needs no
// constructor.
func (dt *DeadlineTimer) expiredLocked() chan struct{} {
	if dt.expired == nil {
		dt.expired = make(chan struct{})
	}
	return dt.expired
}

// Set lets callers bound tunnel I/O without cancelling the shared gRPC stream.
func (dt *DeadlineTimer) Set(deadline time.Time) {
	dt.set(deadline)
}

// Wait lets blocked tunnel I/O wake without abandoning an in-flight gRPC call.
func (dt *DeadlineTimer) Wait() <-chan struct{} {
	return dt.wait()
}

// Exceeded prevents new tunnel I/O from starting after its caller's budget elapsed.
func (dt *DeadlineTimer) Exceeded() bool {
	return dt.exceeded()
}

func isClosedChan(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}
