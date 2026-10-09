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
	"fmt"
	"io"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/tunnelconn"
)

const tunnelNetwork = "maestro-agent-tunnel"

// DialTunnel opens a tunnel through the Agent to target (host:port). It returns
// only after the Agent has connected to target. Cancel ctx or call Close to tear
// the tunnel down.
func DialTunnel(ctx context.Context, agent *grpc.ClientConn, target string) (*tunnelconn.Conn, error) {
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
	return tunnelconn.New(
		grpcTunnelStream{stream: stream, cancel: cancel},
		tunnelconn.Addr{Net: tunnelNetwork, Label: "agent"},
		tunnelconn.Addr{Net: tunnelNetwork, Label: target},
	), nil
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

// grpcTunnelStream adapts the raw-codec Dial stream to tunnelconn.Stream. Each
// message is one data frame, and gRPC's own half-close carries CloseWrite.
type grpcTunnelStream struct {
	stream grpc.ClientStream
	cancel context.CancelFunc
}

func (s grpcTunnelStream) Recv() ([]byte, error) {
	var frame []byte
	if err := s.stream.RecvMsg(&frame); err != nil {
		return nil, err
	}
	return frame, nil
}

func (s grpcTunnelStream) Send(frame []byte) error { return s.stream.SendMsg(&frame) }
func (s grpcTunnelStream) CloseSend() error        { return s.stream.CloseSend() }
func (s grpcTunnelStream) Close()                  { s.cancel() }
