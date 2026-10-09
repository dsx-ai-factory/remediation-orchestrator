// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

// Package tunnelconn adapts a framed, bidirectional stream into a net.Conn
// with TCP-like deadline and half-close semantics. Both Agent tunnel
// transports build on it so their net.Conn behavior cannot diverge.
package tunnelconn

import (
	"bytes"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// ChunkSize caps the payload of a single data frame put on a Stream. It matches
// gRPC's initial HTTP/2 flow-control window.
const ChunkSize = 64 * 1024

// Stream is the transport-specific half of a tunnel connection. Recv returns
// io.EOF once the peer has half-closed and every buffered frame has been
// returned. Close tears the underlying stream down and is called at most
// once; it must unblock a Recv or Send that is in flight.
type Stream interface {
	Recv() ([]byte, error)
	Send(frame []byte) error
	CloseSend() error
	Close()
}

// Addr is the net.Addr both tunnel transports report.
type Addr struct {
	Net   string
	Label string
}

func (a Addr) Network() string { return a.Net }
func (a Addr) String() string  { return a.Label }

// Conn is a net.Conn over a Stream, so callers such as ssh.NewClientConn can
// use it unchanged.
//
// A stream call cannot be abandoned midway, so Read and Write never touch the
// Stream directly: dedicated pump goroutines own Recv and Send for the life of
// the connection and exchange frames over channels. That keeps gRPC's "no
// concurrent RecvMsg, no concurrent SendMsg" rule satisfied even when a
// deadline expires, because an expired Read or Write abandons the channel
// rather than the stream call.
type Conn struct {
	stream   Stream
	local    net.Addr
	remote   net.Addr
	isClosed atomic.Bool

	// closed is closed exactly once by Close and unblocks both pumps and any
	// parked Read or Write.
	closed chan struct{}

	readDeadline  deadlineTimer
	writeDeadline deadlineTimer

	// recv carries frames from the receive pump and is closed when the pump
	// stops; recvErr is then the reason and is safe to read because the close
	// happens after the write.
	recv    chan []byte
	recvErr error

	// send carries work to the send pump, which serializes Send and CloseSend.
	send chan sendRequest
	// sendDone is closed when the send pump exits; sendErr is then the reason.
	sendDone chan struct{}
	sendErr  error

	readMu  sync.Mutex
	pending []byte

	writeMu sync.Mutex
	// sentHalfClose is guarded by writeMu, which Write and CloseWrite already
	// share, so the half-close is the last thing either can put on the wire.
	sentHalfClose bool
}

// sendRequest is one unit of work for the send pump: a data frame, or a
// half-close when halfClose is set.
type sendRequest struct {
	frame     []byte
	halfClose bool
	result    chan error
}

// New wraps an already-connected stream and starts its pumps. The caller is
// responsible for whatever handshake the transport needs before this point.
func New(stream Stream, local, remote net.Addr) *Conn {
	conn := &Conn{
		stream:   stream,
		local:    local,
		remote:   remote,
		closed:   make(chan struct{}),
		recv:     make(chan []byte),
		send:     make(chan sendRequest),
		sendDone: make(chan struct{}),
	}
	go conn.receivePump()
	go conn.sendPump()
	return conn
}

// receivePump is the only caller of Recv. It leaves each frame parked on the
// unbuffered channel until a Read takes it, so transport flow control
// backpressures the peer the way a TCP receive window would.
func (c *Conn) receivePump() {
	defer close(c.recv)
	for {
		frame, err := c.stream.Recv()
		if err != nil {
			c.recvErr = err
			return
		}
		select {
		case c.recv <- frame:
		case <-c.closed:
			c.recvErr = net.ErrClosed
			return
		}
	}
}

// sendPump is the only caller of Send and CloseSend.
func (c *Conn) sendPump() {
	defer close(c.sendDone)
	for {
		select {
		case request := <-c.send:
			var err error
			if request.halfClose {
				err = c.stream.CloseSend()
			} else {
				err = c.stream.Send(request.frame)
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
func (c *Conn) afterClose(err error) error {
	if err != nil && c.isClosed.Load() {
		return net.ErrClosed
	}
	return err
}

// submit hands one request to the send pump and waits for its result. A nil
// timeout channel means the caller has no deadline. When the timeout wins, the
// frame may already be in flight; the pump still completes it, which matches
// how a TCP write that times out still delivers whatever the kernel accepted.
func (c *Conn) submit(request sendRequest, timeout <-chan struct{}) error {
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

func (c *Conn) Read(p []byte) (int, error) {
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

func (c *Conn) Write(p []byte) (int, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.isClosed.Load() {
		return 0, net.ErrClosed
	}
	if c.sentHalfClose {
		// The peer has already forwarded a FIN to the target, so a later frame
		// would be written to a closed socket. net.TCPConn fails the same way,
		// with EPIPE, rather than letting bytes past the half-close.
		return 0, io.ErrClosedPipe
	}
	if c.writeDeadline.exceeded() {
		return 0, os.ErrDeadlineExceeded
	}

	written := 0
	for len(p) > 0 {
		// The transport may still hold the frame after Send returns, and
		// callers may reuse p as soon as Write returns.
		frame := bytes.Clone(p[:min(len(p), ChunkSize)])
		if err := c.submit(sendRequest{frame: frame}, c.writeDeadline.wait()); err != nil {
			return written, err
		}
		written += len(frame)
		p = p[len(frame):]
	}
	return written, nil
}

// CloseWrite half-closes the tunnel; the peer forwards it as a TCP FIN to the
// target while still relaying the target's remaining output. Like
// net.TCPConn.CloseWrite it ignores the write deadline and is idempotent.
func (c *Conn) CloseWrite() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if c.isClosed.Load() {
		return net.ErrClosed
	}
	if c.sentHalfClose {
		return nil
	}
	if err := c.submit(sendRequest{halfClose: true}, nil); err != nil {
		return err
	}
	c.sentHalfClose = true
	return nil
}

func (c *Conn) Close() error {
	if c.isClosed.Swap(true) {
		return nil
	}
	close(c.closed)
	c.stream.Close()
	return nil
}

// Done is closed once Close has been called, so an owner can tie the
// connection's lifetime to a context without polling.
func (c *Conn) Done() <-chan struct{} {
	return c.closed
}

func (c *Conn) LocalAddr() net.Addr  { return c.local }
func (c *Conn) RemoteAddr() net.Addr { return c.remote }

func (c *Conn) SetDeadline(deadline time.Time) error {
	c.readDeadline.set(deadline)
	c.writeDeadline.set(deadline)
	return nil
}

func (c *Conn) SetReadDeadline(deadline time.Time) error {
	c.readDeadline.set(deadline)
	return nil
}

func (c *Conn) SetWriteDeadline(deadline time.Time) error {
	c.writeDeadline.set(deadline)
	return nil
}
