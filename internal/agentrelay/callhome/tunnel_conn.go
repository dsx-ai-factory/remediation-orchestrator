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
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

const callHomeTunnelChunkSize = 32 * 1024

type callHomeTunnelStream interface {
	Context() context.Context
	Send(*callhomev1.TunnelMessage) error
	Recv() (*callhomev1.TunnelMessage, error)
}

type callHomeTunnelConn struct {
	stream      callHomeTunnelStream
	closeStream func()
	target      string
	closed      chan struct{}

	isClosed atomic.Bool
	recv     chan []byte
	recvErr  error
	send     chan callHomeTunnelSend
	sendDone chan struct{}
	sendErr  error

	readDeadline  agentrelay.DeadlineTimer
	writeDeadline agentrelay.DeadlineTimer
	readMu        sync.Mutex
	writeMu       sync.Mutex
	pendingRead   []byte
	// sentHalfClose is guarded by writeMu, which Write and CloseWrite already
	// share, so the half-close is the last thing either can put on the wire.
	sentHalfClose bool
}

type callHomeTunnelSend struct {
	data       []byte
	halfClose  bool
	completion chan error
}

func newCallHomeTunnelConn(ctx context.Context, target string, stream callHomeTunnelStream, closeStream func()) (*callHomeTunnelConn, error) {
	message, err := receiveInitialTunnelMessage(ctx, stream, closeStream)
	if err != nil {
		return nil, err
	}
	if relayErr := message.GetError(); relayErr != nil {
		return nil, &RelayError{Code: relayErr.GetCode(), Message: relayErr.GetMessage(), Retryable: relayErr.GetRetryable()}
	}
	if message.GetConnected() == nil {
		return nil, errors.New("Agent did not confirm tunnel connection")
	}
	connection := &callHomeTunnelConn{
		stream:      stream,
		closeStream: closeStream,
		target:      target,
		closed:      make(chan struct{}),
		recv:        make(chan []byte),
		send:        make(chan callHomeTunnelSend),
		sendDone:    make(chan struct{}),
	}
	go connection.receivePump()
	go connection.sendPump()
	return connection, nil
}

func receiveInitialTunnelMessage(ctx context.Context, stream callHomeTunnelStream, closeStream func()) (*callhomev1.TunnelMessage, error) {
	type result struct {
		message *callhomev1.TunnelMessage
		err     error
	}
	received := make(chan result, 1)
	go func() {
		message, err := stream.Recv()
		received <- result{message: message, err: err}
	}()
	select {
	case incoming := <-received:
		if incoming.err != nil {
			return nil, fmt.Errorf("receive initial Agent tunnel message: %w", incoming.err)
		}
		return incoming.message, nil
	case <-ctx.Done():
		closeStream()
		return nil, ctx.Err()
	}
}

func (c *callHomeTunnelConn) receivePump() {
	defer close(c.recv)
	for {
		message, err := c.stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.recvErr = io.EOF
			} else {
				c.recvErr = err
			}
			return
		}
		switch payload := message.GetPayload().(type) {
		case *callhomev1.TunnelMessage_Data:
			select {
			case c.recv <- payload.Data.GetData():
			case <-c.closed:
				c.recvErr = net.ErrClosed
				return
			}
		case *callhomev1.TunnelMessage_CloseWrite:
			c.recvErr = io.EOF
			return
		case *callhomev1.TunnelMessage_Error:
			c.recvErr = &RelayError{Code: payload.Error.GetCode(), Message: payload.Error.GetMessage(), Retryable: payload.Error.GetRetryable()}
			return
		default:
			c.recvErr = errors.New("Agent sent an unexpected tunnel message")
			return
		}
	}
}

func (c *callHomeTunnelConn) sendPump() {
	defer close(c.sendDone)
	for {
		select {
		case request := <-c.send:
			message := &callhomev1.TunnelMessage{}
			if request.halfClose {
				message.Payload = &callhomev1.TunnelMessage_CloseWrite{CloseWrite: &callhomev1.TunnelCloseWrite{}}
			} else {
				message.Payload = &callhomev1.TunnelMessage_Data{Data: &callhomev1.TunnelData{Data: request.data}}
			}
			err := c.stream.Send(message)
			request.completion <- err
			if err != nil {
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
func (c *callHomeTunnelConn) afterClose(err error) error {
	if err != nil && c.isClosed.Load() {
		return net.ErrClosed
	}
	return err
}

func (c *callHomeTunnelConn) submit(request callHomeTunnelSend, timeout <-chan struct{}) error {
	request.completion = make(chan error, 1)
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
	case err := <-request.completion:
		return c.afterClose(err)
	case <-timeout:
		return os.ErrDeadlineExceeded
	case <-c.closed:
		return net.ErrClosed
	}
}

func (c *callHomeTunnelConn) Read(buffer []byte) (int, error) {
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.isClosed.Load() {
		return 0, net.ErrClosed
	}
	if c.readDeadline.Exceeded() {
		return 0, os.ErrDeadlineExceeded
	}
	for len(c.pendingRead) == 0 {
		select {
		case data, ok := <-c.recv:
			if !ok {
				return 0, c.afterClose(c.recvErr)
			}
			c.pendingRead = data
		case <-c.readDeadline.Wait():
			return 0, os.ErrDeadlineExceeded
		case <-c.closed:
			return 0, net.ErrClosed
		}
	}
	n := copy(buffer, c.pendingRead)
	c.pendingRead = c.pendingRead[n:]
	return n, nil
}

func (c *callHomeTunnelConn) Write(data []byte) (int, error) {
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
	if c.writeDeadline.Exceeded() {
		return 0, os.ErrDeadlineExceeded
	}
	written := 0
	for len(data) > 0 {
		frame := bytes.Clone(data[:min(len(data), callHomeTunnelChunkSize)])
		if err := c.submit(callHomeTunnelSend{data: frame}, c.writeDeadline.Wait()); err != nil {
			return written, err
		}
		written += len(frame)
		data = data[len(frame):]
	}
	return written, nil
}

// CloseWrite half-closes the tunnel; the Agent forwards it as a TCP FIN to the
// target while still relaying the target's remaining output. Like
// net.TCPConn.CloseWrite it ignores the write deadline and is idempotent.
func (c *callHomeTunnelConn) CloseWrite() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.isClosed.Load() {
		return net.ErrClosed
	}
	if c.sentHalfClose {
		return nil
	}
	if err := c.submit(callHomeTunnelSend{halfClose: true}, nil); err != nil {
		return err
	}
	c.sentHalfClose = true
	return nil
}

func (c *callHomeTunnelConn) Close() error {
	if c.isClosed.Swap(true) {
		return nil
	}
	close(c.closed)
	c.closeStream()
	return nil
}

func (c *callHomeTunnelConn) Done() <-chan struct{} {
	return c.closed
}

func (c *callHomeTunnelConn) LocalAddr() net.Addr  { return callHomeTunnelAddr("maestro") }
func (c *callHomeTunnelConn) RemoteAddr() net.Addr { return callHomeTunnelAddr(c.target) }

func (c *callHomeTunnelConn) SetDeadline(deadline time.Time) error {
	c.readDeadline.Set(deadline)
	c.writeDeadline.Set(deadline)
	return nil
}

func (c *callHomeTunnelConn) SetReadDeadline(deadline time.Time) error {
	c.readDeadline.Set(deadline)
	return nil
}

func (c *callHomeTunnelConn) SetWriteDeadline(deadline time.Time) error {
	c.writeDeadline.Set(deadline)
	return nil
}

type callHomeTunnelAddr string

func (callHomeTunnelAddr) Network() string  { return "maestro-agent-call-home" }
func (a callHomeTunnelAddr) String() string { return string(a) }
