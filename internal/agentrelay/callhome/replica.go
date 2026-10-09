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
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/tunnelconn"
)

// ReplicaAuthorizer prevents forwarding RPCs from bypassing authentication
// between Remediation Orchestrator replicas.
type ReplicaAuthorizer interface {
	AuthorizeReplica(context.Context) error
}

// ReplicaClientResolver keeps replica discovery and transport credentials out
// of request routing so callers cannot select an unauthenticated connection.
type ReplicaClientResolver interface {
	ResolveReplica(context.Context, string) (callhomev1.MaestroReplicaRelayClient, error)
}

// ReplicaServerConfig contains the local dispatcher and internal caller policy.
type ReplicaServerConfig struct {
	Dispatcher *Dispatcher
	Authorizer ReplicaAuthorizer
}

// Validate rejects an internal forwarding service without authorization.
func (c ReplicaServerConfig) Validate() error {
	switch {
	case c.Dispatcher == nil:
		return errors.New("Agent dispatcher is required")
	case c.Authorizer == nil:
		return errors.New("Maestro replica authorizer is required")
	default:
		return nil
	}
}

// ReplicaServer receives operations that another Remediation Orchestrator replica resolved to
// this replica's Agent session.
type ReplicaServer struct {
	callhomev1.UnimplementedMaestroReplicaRelayServer
	dispatcher *Dispatcher
	authorizer ReplicaAuthorizer
}

func newReplicaServer(config ReplicaServerConfig) (*ReplicaServer, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &ReplicaServer{dispatcher: config.Dispatcher, authorizer: config.Authorizer}, nil
}

// RegisterReplicaServer keeps construction and registration atomic so a
// configured relay cannot be omitted from its host gRPC server.
func RegisterReplicaServer(registrar *grpc.Server, config ReplicaServerConfig) (*ReplicaServer, error) {
	if registrar == nil {
		return nil, errors.New("gRPC service registrar is required")
	}
	server, err := newReplicaServer(config)
	if err != nil {
		return nil, err
	}
	callhomev1.RegisterMaestroReplicaRelayServer(registrar, server)
	return server, nil
}

// Relay revalidates the selected session before dispatching a forwarded REST
// or unary gRPC operation.
func (s *ReplicaServer) Relay(ctx context.Context, request *callhomev1.ReplicaRelayRequest) (*callhomev1.RelayResponse, error) {
	if err := s.authorizer.AuthorizeReplica(ctx); err != nil {
		return nil, status.Error(codes.PermissionDenied, "caller is not an authorized Maestro replica")
	}
	key, sessionID, relay, err := validateReplicaRelayRequest(request)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	response, err := s.dispatcher.dispatchExpected(ctx, key, sessionID, relay)
	if err != nil {
		return nil, replicaDispatchStatus(err)
	}
	return response, nil
}

// Tunnel revalidates ownership before bridging an internal stream to the
// Agent-initiated tunnel owned by this replica.
func (s *ReplicaServer) Tunnel(stream callhomev1.MaestroReplicaRelay_TunnelServer) error {
	if err := s.authorizer.AuthorizeReplica(stream.Context()); err != nil {
		return status.Error(codes.PermissionDenied, "caller is not an authorized Maestro replica")
	}
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	key, sessionID, target, deadline, err := validateReplicaTunnelOpen(first.GetReplicaOpen())
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	connection, err := s.dispatcher.openTunnelExpected(stream.Context(), key, sessionID, target, deadline)
	if err != nil {
		return sendReplicaTunnelError(stream, err)
	}
	defer connection.Close()
	if sendErr := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Connected{Connected: &callhomev1.TunnelConnected{}},
	}); sendErr != nil {
		return fmt.Errorf("confirm forwarded tunnel connection: %w", sendErr)
	}
	return bridgeReplicaTunnel(stream, connection)
}

func validateReplicaRelayRequest(request *callhomev1.ReplicaRelayRequest) (SessionKey, uuid.UUID, *callhomev1.RelayRequest, error) {
	if request == nil {
		return SessionKey{}, uuid.Nil, nil, errors.New("replica relay request is required")
	}
	tenantUUID, err := uuid.Parse(request.GetTenantUuid())
	if err != nil {
		return SessionKey{}, uuid.Nil, nil, errors.New("tenant UUID is invalid")
	}
	if request.GetSiteId() == "" {
		return SessionKey{}, uuid.Nil, nil, errors.New("site ID is required")
	}
	sessionID, err := uuid.Parse(request.GetExpectedSessionId())
	if err != nil {
		return SessionKey{}, uuid.Nil, nil, errors.New("expected session ID is invalid")
	}
	relay := request.GetRequest()
	if relay == nil || relay.GetRequestId() == "" || relay.GetDeadline() == nil || relay.GetDeadline().CheckValid() != nil {
		return SessionKey{}, uuid.Nil, nil, errors.New("relay request correlation and deadline are required")
	}
	if relay.GetRest() == nil && relay.GetGrpc() == nil {
		return SessionKey{}, uuid.Nil, nil, errors.New("relay operation is required")
	}
	return SessionKey{TenantUUID: tenantUUID, SiteID: request.GetSiteId()}, sessionID, relay, nil
}

func validateReplicaTunnelOpen(open *callhomev1.ReplicaTunnelOpen) (SessionKey, uuid.UUID, string, time.Time, error) {
	if open == nil {
		return SessionKey{}, uuid.Nil, "", time.Time{}, errors.New("first tunnel message must contain replica routing information")
	}
	tenantUUID, err := uuid.Parse(open.GetTenantUuid())
	if err != nil {
		return SessionKey{}, uuid.Nil, "", time.Time{}, errors.New("tenant UUID is invalid")
	}
	if open.GetSiteId() == "" || open.GetTarget() == "" {
		return SessionKey{}, uuid.Nil, "", time.Time{}, errors.New("site ID and tunnel target are required")
	}
	sessionID, err := uuid.Parse(open.GetExpectedSessionId())
	if err != nil {
		return SessionKey{}, uuid.Nil, "", time.Time{}, errors.New("expected session ID is invalid")
	}
	if open.GetDeadline() == nil || open.GetDeadline().CheckValid() != nil || !open.GetDeadline().AsTime().After(time.Now()) {
		return SessionKey{}, uuid.Nil, "", time.Time{}, errors.New("tunnel deadline is invalid")
	}
	return SessionKey{TenantUUID: tenantUUID, SiteID: open.GetSiteId()}, sessionID, open.GetTarget(), open.GetDeadline().AsTime(), nil
}

func replicaDispatchStatus(err error) error {
	switch {
	case errors.Is(err, ErrExpectedSessionMismatch):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, ErrSessionNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, ErrLocalSessionUnavailable):
		return status.Error(codes.Unavailable, err.Error())
	case errors.Is(err, ErrCapabilityUnavailable):
		return status.Error(codes.Unimplemented, err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	default:
		return status.Error(codes.Internal, "dispatch forwarded Agent operation")
	}
}

func sendReplicaTunnelError(stream callhomev1.MaestroReplicaRelay_TunnelServer, err error) error {
	code := callhomev1.ErrorCode_ERROR_CODE_INTERNAL
	retryable := false
	switch {
	case errors.Is(err, ErrExpectedSessionMismatch):
		code = callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE
		retryable = true
	case errors.Is(err, ErrSessionNotFound), errors.Is(err, ErrLocalSessionUnavailable):
		code = callhomev1.ErrorCode_ERROR_CODE_UPSTREAM_UNAVAILABLE
		retryable = true
	case errors.Is(err, ErrCapabilityUnavailable):
		code = callhomev1.ErrorCode_ERROR_CODE_UNSUPPORTED_OPERATION
	case errors.Is(err, context.Canceled):
		code = callhomev1.ErrorCode_ERROR_CODE_CANCELLED
	case errors.Is(err, context.DeadlineExceeded):
		code = callhomev1.ErrorCode_ERROR_CODE_DEADLINE_EXCEEDED
	}
	if sendErr := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Error{Error: &callhomev1.RelayError{
			Code: code, Message: err.Error(), Retryable: retryable,
		}},
	}); sendErr != nil {
		return errors.Join(err, sendErr)
	}
	return nil
}

func bridgeReplicaTunnel(stream callhomev1.MaestroReplicaRelay_TunnelServer, connection net.Conn) error {
	streamDone := make(chan error, 1)
	go func() { streamDone <- copyReplicaStreamToConn(stream, connection) }()
	connectionDone := make(chan error, 1)
	go func() { connectionDone <- copyConnToReplicaStream(connection, stream) }()
	for streamDone != nil || connectionDone != nil {
		select {
		case err := <-streamDone:
			if err != nil {
				return err
			}
			streamDone = nil
		case err := <-connectionDone:
			if err != nil {
				return err
			}
			connectionDone = nil
		case <-stream.Context().Done():
			return nil
		}
	}
	return nil
}

func copyReplicaStreamToConn(stream callhomev1.MaestroReplicaRelay_TunnelServer, connection net.Conn) error {
	for {
		message, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return closeWrite(connection)
		}
		if err != nil {
			return err
		}
		switch payload := message.GetPayload().(type) {
		case *callhomev1.TunnelMessage_Data:
			if _, err := connection.Write(payload.Data.GetData()); err != nil {
				return err
			}
		case *callhomev1.TunnelMessage_CloseWrite:
			return closeWrite(connection)
		default:
			return fmt.Errorf("unexpected forwarded tunnel message %T", payload)
		}
	}
}

func copyConnToReplicaStream(connection net.Conn, stream callhomev1.MaestroReplicaRelay_TunnelServer) error {
	buffer := make([]byte, tunnelconn.ChunkSize)
	for {
		n, err := connection.Read(buffer)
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

func closeWrite(connection net.Conn) error {
	halfCloser, ok := connection.(interface{ CloseWrite() error })
	if !ok {
		return errors.New("forwarded tunnel connection does not support half-close")
	}
	return halfCloser.CloseWrite()
}

// GRPCReplicaForwarder resolves replica clients without owning connection or
// certificate lifecycle, which remains a runtime wiring concern.
type GRPCReplicaForwarder struct {
	resolver ReplicaClientResolver
}

// NewGRPCReplicaForwarder rejects a missing internal replica resolver.
func NewGRPCReplicaForwarder(resolver ReplicaClientResolver) (*GRPCReplicaForwarder, error) {
	if resolver == nil {
		return nil, errors.New("Maestro replica client resolver is required")
	}
	return &GRPCReplicaForwarder{resolver: resolver}, nil
}

// Relay forwards a correlated operation to its database-selected owner.
func (f *GRPCReplicaForwarder) Relay(
	ctx context.Context,
	ownerReplica string,
	key SessionKey,
	expectedSessionID uuid.UUID,
	request *callhomev1.RelayRequest,
) (*callhomev1.RelayResponse, error) {
	client, err := f.resolver.ResolveReplica(ctx, ownerReplica)
	if err != nil {
		return nil, fmt.Errorf("resolve Maestro replica %q: %w", ownerReplica, err)
	}
	response, err := client.Relay(ctx, &callhomev1.ReplicaRelayRequest{
		TenantUuid:        key.TenantUUID.String(),
		SiteId:            key.SiteID,
		ExpectedSessionId: expectedSessionID.String(),
		Request:           request,
	})
	if status.Code(err) == codes.FailedPrecondition {
		return nil, ErrExpectedSessionMismatch
	}
	if status.Code(err) == codes.Unimplemented {
		return nil, ErrCapabilityUnavailable
	}
	if err != nil {
		return nil, fmt.Errorf("forward Agent operation to replica %q: %w", ownerReplica, err)
	}
	return response, nil
}

// OpenTunnel forwards setup to the owning replica and returns a net.Conn over
// the internal bidirectional stream.
func (f *GRPCReplicaForwarder) OpenTunnel(
	ctx context.Context,
	setupDeadline time.Time,
	ownerReplica string,
	key SessionKey,
	expectedSessionID uuid.UUID,
	target string,
) (net.Conn, error) {
	setupCtx, cancelSetup := context.WithDeadline(ctx, setupDeadline)
	defer cancelSetup()
	client, err := f.resolver.ResolveReplica(setupCtx, ownerReplica)
	if err != nil {
		return nil, fmt.Errorf("resolve Maestro replica %q: %w", ownerReplica, err)
	}
	streamCtx, cancelStream := context.WithCancel(ctx)
	stream, err := client.Tunnel(streamCtx)
	if err != nil {
		cancelStream()
		return nil, fmt.Errorf("open forwarded tunnel to replica %q: %w", ownerReplica, err)
	}
	if sendErr := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_ReplicaOpen{ReplicaOpen: &callhomev1.ReplicaTunnelOpen{
			TenantUuid:        key.TenantUUID.String(),
			SiteId:            key.SiteID,
			ExpectedSessionId: expectedSessionID.String(),
			Target:            target,
			Deadline:          timestamppb.New(setupDeadline),
		}},
	}); sendErr != nil {
		cancelStream()
		return nil, fmt.Errorf("send forwarded tunnel request to replica %q: %w", ownerReplica, sendErr)
	}
	closeStream := func() {
		_ = stream.CloseSend()
		cancelStream()
	}
	connection, err := newCallHomeTunnelConn(setupCtx, target, stream, closeStream)
	if err != nil {
		closeStream()
		return nil, fmt.Errorf("connect forwarded tunnel through replica %q: %w", ownerReplica, err)
	}
	return connection, nil
}
