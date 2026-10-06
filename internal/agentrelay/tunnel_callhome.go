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
	"time"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

// CallHomeTunnelStream is the common typed surface implemented by both sides
// of the generated Tunnel RPC. Keeping the relay independent of a particular
// side lets Remediation Orchestrator initiate the operation while the Agent initiates the RPC.
type CallHomeTunnelStream interface {
	Context() context.Context
	Send(*callhomev1.TunnelMessage) error
	Recv() (*callhomev1.TunnelMessage, error)
}

// DialCallHome validates and connects target, then relays its TCP bytes over
// an Agent-initiated Tunnel RPC. The caller must complete the attach handshake
// before invoking this method.
func (s *TunnelServer) DialCallHome(setupCtx context.Context, target string, stream CallHomeTunnelStream) error {
	audit := tunnelAudit{logger: s.logger, peer: "maestro-call-home", target: target}
	select {
	case s.slots <- struct{}{}:
	case <-setupCtx.Done():
		return setupCtx.Err()
	case <-stream.Context().Done():
		return stream.Context().Err()
	default:
		return sendCallHomeTunnelError(stream, audit, callhomev1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "too many concurrent tunnels", true)
	}
	defer func() { <-s.slots }()

	address, err := s.policy.Resolve(setupCtx, target)
	switch {
	case errors.Is(err, ErrTunnelTargetDenied):
		return sendCallHomeTunnelError(stream, audit, callhomev1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, err.Error(), false)
	case errors.Is(err, ErrTunnelTargetInvalid):
		return sendCallHomeTunnelError(stream, audit, callhomev1.ErrorCode_ERROR_CODE_INVALID_REQUEST, err.Error(), false)
	case err != nil:
		return sendCallHomeTunnelError(stream, audit, callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE, err.Error(), true)
	}
	audit.address = address.String()

	connection, err := s.dialer.DialContext(setupCtx, "tcp", address.String())
	if err != nil {
		return sendCallHomeTunnelError(stream, audit, callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE, fmt.Sprintf("dial tunnel target: %v", err), true)
	}
	defer connection.Close()

	start := time.Now()
	if err := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Connected{Connected: &callhomev1.TunnelConnected{}},
	}); err != nil {
		return audit.closed(start, err)
	}
	audit.opened()

	tcpConnection, ok := connection.(*net.TCPConn)
	if !ok {
		return audit.closed(start, errors.New("TCP dial returned a non-TCP connection"))
	}
	maestroDone := make(chan error, 1)
	go func() { maestroDone <- copyCallHomeStreamToConn(stream, tcpConnection) }()
	targetDone := make(chan error, 1)
	go func() { targetDone <- copyConnToCallHomeStream(connection, stream) }()

	for maestroDone != nil || targetDone != nil {
		select {
		case err := <-maestroDone:
			if err != nil {
				return audit.closed(start, err)
			}
			maestroDone = nil
		case err := <-targetDone:
			if err != nil {
				return audit.closed(start, err)
			}
			targetDone = nil
		case <-stream.Context().Done():
			return audit.closed(start, stream.Context().Err())
		}
	}
	return audit.closed(start, nil)
}

func sendCallHomeTunnelError(stream CallHomeTunnelStream, audit tunnelAudit, code callhomev1.ErrorCode, message string, retryable bool) error {
	err := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Error{Error: &callhomev1.RelayError{
			Code:      code,
			Message:   message,
			Retryable: retryable,
		}},
	})
	if err != nil {
		return audit.reject(errors.Join(errors.New(message), err))
	}
	return audit.reject(errors.New(message))
}

func copyCallHomeStreamToConn(stream CallHomeTunnelStream, upstream *net.TCPConn) error {
	for {
		message, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return upstream.CloseWrite()
		}
		if err != nil {
			return err
		}
		switch payload := message.GetPayload().(type) {
		case *callhomev1.TunnelMessage_Data:
			if len(payload.Data.GetData()) > tunnelChunkSize {
				return fmt.Errorf("tunnel data frame exceeds %d bytes", tunnelChunkSize)
			}
			if _, err := upstream.Write(payload.Data.GetData()); err != nil {
				return err
			}
		case *callhomev1.TunnelMessage_CloseWrite:
			return upstream.CloseWrite()
		case nil:
			return errors.New("empty tunnel message")
		default:
			return fmt.Errorf("unexpected tunnel message %T after connection", payload)
		}
	}
}

func copyConnToCallHomeStream(upstream net.Conn, stream CallHomeTunnelStream) error {
	buffer := make([]byte, tunnelChunkSize)
	for {
		n, err := upstream.Read(buffer)
		if n > 0 {
			if sendErr := stream.Send(&callhomev1.TunnelMessage{
				Payload: &callhomev1.TunnelMessage_Data{Data: &callhomev1.TunnelData{Data: bytes.Clone(buffer[:n])}},
			}); sendErr != nil {
				return sendErr
			}
		}
		if errors.Is(err, io.EOF) {
			return stream.Send(&callhomev1.TunnelMessage{
				Payload: &callhomev1.TunnelMessage_CloseWrite{CloseWrite: &callhomev1.TunnelCloseWrite{}},
			})
		}
		if err != nil {
			return err
		}
	}
}
