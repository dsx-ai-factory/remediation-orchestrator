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
	"fmt"
	"io"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/tunnelconn"
)

const callHomeTunnelNetwork = "maestro-agent-call-home"

type callHomeTunnelStream interface {
	Send(*callhomev1.TunnelMessage) error
	Recv() (*callhomev1.TunnelMessage, error)
}

// newCallHomeTunnelConn waits for the Agent to confirm the upstream connection,
// then wraps the stream as a net.Conn. closeStream must end the underlying
// stream so both pumps unblock; it is called at most once.
func newCallHomeTunnelConn(ctx context.Context, target string, stream callHomeTunnelStream, closeStream func()) (*tunnelconn.Conn, error) {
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
	return tunnelconn.New(
		&callHomeFrameStream{stream: stream, closeStream: closeStream},
		tunnelconn.Addr{Net: callHomeTunnelNetwork, Label: "maestro"},
		tunnelconn.Addr{Net: callHomeTunnelNetwork, Label: target},
	), nil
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

// callHomeFrameStream adapts the TunnelMessage protocol to tunnelconn.Stream.
// Unlike the Dial transport, half-close and relay errors travel as explicit
// messages rather than through gRPC stream state.
type callHomeFrameStream struct {
	stream      callHomeTunnelStream
	closeStream func()
}

func (s *callHomeFrameStream) Recv() ([]byte, error) {
	message, err := s.stream.Recv()
	if err != nil {
		return nil, err
	}
	switch payload := message.GetPayload().(type) {
	case *callhomev1.TunnelMessage_Data:
		return payload.Data.GetData(), nil
	case *callhomev1.TunnelMessage_CloseWrite:
		return nil, io.EOF
	case *callhomev1.TunnelMessage_Error:
		return nil, &RelayError{Code: payload.Error.GetCode(), Message: payload.Error.GetMessage(), Retryable: payload.Error.GetRetryable()}
	default:
		return nil, errors.New("Agent sent an unexpected tunnel message")
	}
}

func (s *callHomeFrameStream) Send(frame []byte) error {
	return s.stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Data{Data: &callhomev1.TunnelData{Data: frame}},
	})
}

func (s *callHomeFrameStream) CloseSend() error {
	return s.stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_CloseWrite{CloseWrite: &callhomev1.TunnelCloseWrite{}},
	})
}

func (s *callHomeFrameStream) Close() { s.closeStream() }
