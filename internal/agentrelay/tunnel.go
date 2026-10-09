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
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/tunnelconn"
)

const (
	// TunnelTargetMetadataKey carries the host:port the Agent should dial.
	// This helps keep control metadata cleanly seperated from the tunneled payload,
	// and allows the dial() method to validate the target and connect before reading the message body.
	TunnelTargetMetadataKey = "x-maestro-tunnel-target"

	tunnelServiceName      = "maestro.agent.v1.Tunnel"
	tunnelDialMethod       = "/" + tunnelServiceName + "/Dial"
	tunnelConnectedKey     = "x-maestro-tunnel"
	tunnelConnectedValue   = "connected"
	tunnelUpstreamDialWait = 10 * time.Second
)

var tunnelStreamDesc = grpc.StreamDesc{
	StreamName:    "Dial",
	ServerStreams: true,
	ClientStreams: true,
}

// TunnelServer relays opaque TCP bytes so SSH stays end-to-end encrypted and
// the Agent never holds credentials for tunnel targets. Anyone holding a
// client certificate signed by the relay's CA can open a tunnel, so every
// dial is logged and the number of concurrent tunnels is capped to keep a
// single Agent process from being exhausted.
type TunnelServer struct {
	policy *TunnelPolicy
	dialer net.Dialer
	logger *slog.Logger
	slots  chan struct{}
}

// NewTunnelServer rejects a missing policy, a non-positive concurrency cap, or
// a missing logger at startup so the tunnel can never run unaudited, unbounded,
// or without an allowlist.
func NewTunnelServer(policy *TunnelPolicy, maxConcurrent int, logger *slog.Logger) (*TunnelServer, error) {
	if policy == nil {
		return nil, errors.New("tunnel policy is required")
	}
	if maxConcurrent < 1 {
		return nil, fmt.Errorf("tunnel max concurrent must be at least 1, got %d", maxConcurrent)
	}
	if logger == nil {
		return nil, errors.New("tunnel logger is required")
	}
	return &TunnelServer{
		policy: policy,
		dialer: net.Dialer{Timeout: tunnelUpstreamDialWait},
		logger: logger,
		slots:  make(chan struct{}, maxConcurrent),
	}, nil
}

// Register uses a hand-written descriptor because the Agent server forces the
// raw codec, so generated protobuf handlers would never receive typed messages.
// The server must force rawCodec, which GRPCRelay.ServerOptions does.
func (s *TunnelServer) Register(registrar grpc.ServiceRegistrar) {
	desc := tunnelStreamDesc
	desc.Handler = func(_ any, stream grpc.ServerStream) error { return s.dial(stream) }
	registrar.RegisterService(&grpc.ServiceDesc{
		ServiceName: tunnelServiceName,
		HandlerType: (*any)(nil),
		Streams:     []grpc.StreamDesc{desc},
	}, s)
}

// tunnelAudit carries the fields common to every audit log line for one Dial
// call, so each early-return path only needs to add what it learned before
// bailing out.
type tunnelAudit struct {
	logger  *slog.Logger
	peer    string
	target  string
	address string
}

func (a tunnelAudit) reject(err error) error {
	attrs := []any{slog.String("peer", a.peer)}
	if a.target != "" {
		attrs = append(attrs, slog.String("target", a.target))
	}
	if a.address != "" {
		attrs = append(attrs, slog.String("address", a.address))
	}
	attrs = append(attrs, slog.String("outcome", status.Code(err).String()))
	a.logger.Warn("tunnel rejected", attrs...)
	return err
}

func (a tunnelAudit) opened() {
	a.logger.Info("tunnel opened",
		slog.String("peer", a.peer),
		slog.String("target", a.target),
		slog.String("address", a.address))
}

func (a tunnelAudit) closed(start time.Time, err error) error {
	a.logger.Info("tunnel closed",
		slog.String("peer", a.peer),
		slog.String("target", a.target),
		slog.String("address", a.address),
		slog.String("outcome", status.Code(err).String()),
		slog.Duration("duration", time.Since(start)))
	return err
}

func (s *TunnelServer) dial(stream grpc.ServerStream) error {
	ctx := stream.Context()
	audit := tunnelAudit{logger: s.logger, peer: peerIdentity(ctx)}

	incoming, _ := metadata.FromIncomingContext(ctx)
	targets := incoming.Get(TunnelTargetMetadataKey)
	if len(targets) != 1 {
		return audit.reject(status.Errorf(codes.InvalidArgument, "exactly one %s metadata value is required", TunnelTargetMetadataKey))
	}
	audit.target = targets[0]

	select {
	case s.slots <- struct{}{}:
	default:
		return audit.reject(status.Error(codes.ResourceExhausted, "too many concurrent tunnels"))
	}
	defer func() { <-s.slots }()

	address, err := s.policy.Resolve(ctx, audit.target)
	switch {
	case errors.Is(err, ErrTunnelTargetDenied):
		return audit.reject(status.Error(codes.PermissionDenied, err.Error()))
	case errors.Is(err, ErrTunnelTargetInvalid):
		return audit.reject(status.Error(codes.InvalidArgument, err.Error()))
	case err != nil:
		return audit.reject(status.Error(codes.Unavailable, err.Error()))
	}
	audit.address = address.String()

	upstream, err := s.dialer.DialContext(ctx, "tcp", address.String())
	if err != nil {
		return audit.reject(status.Errorf(codes.Unavailable, "dial tunnel target %s: %v", address, err))
	}
	defer upstream.Close()

	start := time.Now()
	// DialTunnel waits for this header so dial failures surface from DialTunnel
	// instead of from the caller's first Read.
	if err := stream.SendHeader(metadata.Pairs(tunnelConnectedKey, tunnelConnectedValue)); err != nil {
		return audit.closed(start, err)
	}
	audit.opened()

	clientDone := make(chan error, 1)
	go func() { clientDone <- copyStreamToConn(stream, upstream.(*net.TCPConn)) }()
	upstreamDone := make(chan error, 1)
	go func() { upstreamDone <- copyConnToStream(upstream, stream) }()
	for {
		select {
		case err := <-upstreamDone:
			return audit.closed(start, err)
		case err := <-clientDone:
			if err != nil {
				return audit.closed(start, err)
			}
			// A nil channel blocks forever, so after the client half-closes only
			// the upstream can end the session.
			clientDone = nil
		case <-ctx.Done():
			// Fires on client cancel, deadline expiry, transport death, or
			// server shutdown. This is the only exit once the client has
			// half-closed: copyStreamToConn has already returned, so a target
			// that never closes its idle half would otherwise pin this handler
			// and the upstream socket forever.
			err := ctx.Err()
			if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
				err = context.DeadlineExceeded
			}
			return audit.closed(start, status.FromContextError(err).Err())
		}
	}
}

// peerIdentity favors the verified client certificate subject so the audit
// log records who a certificate says the caller is, not just where they
// connected from. Tests dial over bufconn or plaintext, so those fall back to
// the peer address.
func peerIdentity(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok {
		return "unknown"
	}
	if tlsInfo, ok := p.AuthInfo.(credentials.TLSInfo); ok {
		if len(tlsInfo.State.VerifiedChains) > 0 && len(tlsInfo.State.VerifiedChains[0]) > 0 {
			return tlsInfo.State.VerifiedChains[0][0].Subject.String()
		}
		if len(tlsInfo.State.PeerCertificates) > 0 {
			return tlsInfo.State.PeerCertificates[0].Subject.String()
		}
	}
	if p.Addr != nil {
		return p.Addr.String()
	}
	return "unknown"
}

func copyStreamToConn(stream grpc.ServerStream, upstream *net.TCPConn) error {
	for {
		var frame []byte
		err := stream.RecvMsg(&frame)
		if errors.Is(err, io.EOF) {
			return upstream.CloseWrite()
		}
		if err != nil {
			return err
		}
		if _, err := upstream.Write(frame); err != nil {
			return err
		}
	}
}

func copyConnToStream(upstream net.Conn, stream grpc.ServerStream) error {
	buffer := make([]byte, tunnelconn.ChunkSize)
	for {
		n, err := upstream.Read(buffer)
		if n > 0 {
			// gRPC may still hold the frame after SendMsg returns, so the read
			// buffer cannot be reused for it.
			frame := bytes.Clone(buffer[:n])
			if sendErr := stream.SendMsg(&frame); sendErr != nil {
				return sendErr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
