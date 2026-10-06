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
	"log/slog"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

const (
	protocolVersion   = 1
	maxIdentityLength = 255
	releaseTimeout    = 5 * time.Second
)

// SessionStore separates durable routing ownership from live streams, which
// remain usable only by the accepting Remediation Orchestrator replica.
type SessionStore interface {
	Claim(context.Context, ClaimSessionParams) (SessionLease, error)
	Renew(context.Context, uuid.UUID, string, uuid.UUID, string, time.Duration) (time.Time, error)
	Release(context.Context, uuid.UUID, string, uuid.UUID, string) error
}

// AgentIdentity is the tenant and site authorized by the connection's client
// identity, rather than by values asserted in the registration payload.
type AgentIdentity struct {
	TenantUUID uuid.UUID
	SiteID     string
}

// IdentityResolver prevents registration payloads from choosing their own
// tenant or site identity.
type IdentityResolver interface {
	ResolveAgentIdentity(context.Context) (AgentIdentity, error)
}

// IdentityResolverFunc keeps simple connection-authentication implementations
// from requiring a wrapper type.
type IdentityResolverFunc func(context.Context) (AgentIdentity, error)

// ResolveAgentIdentity preserves the same authentication boundary for function
// adapters and concrete resolvers.
func (f IdentityResolverFunc) ResolveAgentIdentity(ctx context.Context) (AgentIdentity, error) {
	return f(ctx)
}

// ServerConfig keeps heartbeat and lease policy together so startup validation
// can reject configurations that would expire healthy Agents.
type ServerConfig struct {
	Store             SessionStore
	IdentityResolver  IdentityResolver
	Registry          *Registry
	ReplicaID         string
	HeartbeatInterval time.Duration
	LeaseDuration     time.Duration
	Logger            *slog.Logger
}

// Validate prevents runtime sessions whose leases cannot outlive their expected
// heartbeat interval or whose ownership cannot be authenticated and persisted.
func (c ServerConfig) Validate() error {
	switch {
	case c.Store == nil:
		return errors.New("agent session store is required")
	case c.IdentityResolver == nil:
		return errors.New("Agent identity resolver is required")
	case c.Registry == nil:
		return errors.New("local agent session registry is required")
	case c.ReplicaID == "":
		return errors.New("Maestro replica ID is required")
	case c.HeartbeatInterval <= 0:
		return errors.New("heartbeat interval must be positive")
	case c.LeaseDuration <= c.HeartbeatInterval:
		return errors.New("lease duration must be greater than heartbeat interval")
	case c.Logger == nil:
		return errors.New("logger is required")
	default:
		return nil
	}
}

// Server retains live Agent streams in one replica while publishing their
// renewable ownership through the shared session store.
type Server struct {
	callhomev1.UnimplementedAgentCallHomeServer
	store             SessionStore
	identityResolver  IdentityResolver
	registry          *Registry
	replicaID         string
	heartbeatInterval time.Duration
	leaseDuration     time.Duration
	logger            *slog.Logger
}

// NewServer fails invalid lease and identity configuration before accepting an
// Agent connection.
func NewServer(config ServerConfig) (*Server, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return &Server{
		store:             config.Store,
		identityResolver:  config.IdentityResolver,
		registry:          config.Registry,
		replicaID:         config.ReplicaID,
		heartbeatInterval: config.HeartbeatInterval,
		leaseDuration:     config.LeaseDuration,
		logger:            config.Logger,
	}, nil
}

// Connect requires registration before heartbeats so an unauthenticated or
// unsupported Agent never enters the local routing registry.
func (s *Server) Connect(stream callhomev1.AgentCallHome_ConnectServer) error {
	identity, err := s.identityResolver.ResolveAgentIdentity(stream.Context())
	if err != nil {
		return status.Error(codes.Unauthenticated, "resolve authenticated Agent identity")
	}
	if identity.TenantUUID == uuid.Nil || identity.SiteID == "" {
		return status.Error(codes.Unauthenticated, "authenticated Agent identity is incomplete")
	}

	first, err := stream.Recv()
	if err != nil {
		return receiveError(err)
	}
	registration := first.GetRegister()
	if validationErr := validateRegistration(registration); validationErr != nil {
		return sendRegistrationError(stream, callhomev1.ErrorCode_ERROR_CODE_INVALID_REQUEST, validationErr.Error(), false)
	}
	if registration.GetSiteId() != identity.SiteID {
		return status.Error(codes.PermissionDenied, "registered site does not match authenticated Agent identity")
	}

	sessionID := uuid.New()
	lease, err := s.store.Claim(stream.Context(), ClaimSessionParams{
		TenantUUID:      identity.TenantUUID,
		SiteID:          registration.GetSiteId(),
		AgentInstanceID: registration.GetAgentInstanceId(),
		SessionID:       sessionID,
		OwnerReplica:    s.replicaID,
		LeaseDuration:   s.leaseDuration,
	})
	if err != nil {
		s.logger.Error("failed to claim Agent session", "error", err)
		return sendRegistrationError(stream, callhomev1.ErrorCode_ERROR_CODE_INTERNAL, "register Agent session", true)
	}

	key := SessionKey{TenantUUID: identity.TenantUUID, SiteID: registration.GetSiteId()}
	session := newLocalSession(key, sessionID, lease.SessionGeneration, stream, registration.GetCapabilities())
	if !s.registry.Register(session) {
		return status.Error(codes.Aborted, "Agent session was superseded during registration")
	}
	defer s.closeSession(stream.Context(), key, sessionID)

	if err := session.Send(stream.Context(), &callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_Registration{
			Registration: &callhomev1.RegistrationResult{
				Result: &callhomev1.RegistrationResult_Accepted{
					Accepted: &callhomev1.RegistrationAccepted{
						SessionId:         lease.SessionID.String(),
						HeartbeatInterval: durationpb.New(s.heartbeatInterval),
						ProtocolVersion:   protocolVersion,
					},
				},
			},
		},
	}); err != nil {
		return fmt.Errorf("send Agent registration result: %w", err)
	}

	// Database latency must not consume the replica's local liveness window;
	// PostgreSQL independently rejects renewal after its authoritative expiry.
	return s.serveSession(session, time.Now().Add(s.leaseDuration))
}

type receivedAgentMessage struct {
	message *callhomev1.AgentMessage
	err     error
}

func (s *Server) serveSession(session *LocalSession, leaseDeadline time.Time) error {
	received := make(chan receivedAgentMessage)
	go func() {
		for {
			message, err := session.stream.Recv()
			select {
			case received <- receivedAgentMessage{message: message, err: err}:
			case <-session.stream.Context().Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	timer := time.NewTimer(time.Until(leaseDeadline))
	defer timer.Stop()
	var lastHeartbeat uint64
	for {
		select {
		case <-session.stream.Context().Done():
			return nil
		case <-session.Done():
			return status.Error(codes.Aborted, "Agent session was superseded")
		case <-timer.C:
			return status.Error(codes.DeadlineExceeded, "Agent heartbeat lease expired")
		case incoming := <-received:
			if incoming.err != nil {
				return receiveError(incoming.err)
			}
			if response := incoming.message.GetResponse(); response != nil {
				if !session.complete(response) {
					s.logger.Debug("ignored response for a completed Agent request", slog.String("request_id", response.GetRequestId()))
				}
				continue
			}
			heartbeat := incoming.message.GetHeartbeat()
			if heartbeat == nil {
				return status.Error(codes.FailedPrecondition, "Agent sent an unexpected message after registration")
			}
			if heartbeat.GetSequence() == 0 || heartbeat.GetSequence() <= lastHeartbeat {
				return status.Error(codes.InvalidArgument, "heartbeat sequence must increase")
			}
			if sentAt := heartbeat.GetSentAt(); sentAt == nil || sentAt.CheckValid() != nil {
				return status.Error(codes.InvalidArgument, "heartbeat sent_at is invalid")
			}

			renewCtx, cancelRenew := context.WithDeadline(session.stream.Context(), leaseDeadline)
			_, err := s.store.Renew(
				renewCtx,
				session.key.TenantUUID,
				session.key.SiteID,
				session.id,
				s.replicaID,
				s.leaseDuration,
			)
			cancelRenew()
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return status.Error(codes.DeadlineExceeded, "Agent heartbeat lease expired during renewal")
				}
				if errors.Is(err, ErrSessionNotFound) {
					return status.Error(codes.Aborted, "Agent session ownership was lost")
				}
				return fmt.Errorf("renew Agent session: %w", err)
			}

			lastHeartbeat = heartbeat.GetSequence()
			leaseDeadline = time.Now().Add(s.leaseDuration)
			resetTimer(timer, time.Until(leaseDeadline))
			if err := session.Send(session.stream.Context(), &callhomev1.MaestroMessage{
				Payload: &callhomev1.MaestroMessage_HeartbeatAck{
					HeartbeatAck: &callhomev1.HeartbeatAck{
						Sequence:   lastHeartbeat,
						ReceivedAt: timestamppb.Now(),
					},
				},
			}); err != nil {
				return fmt.Errorf("send Agent heartbeat acknowledgement: %w", err)
			}
		}
	}
}

// Tunnel authenticates and correlates the Agent-initiated stream because
// Remediation Orchestrator cannot open a stream on the Agent-owned Connect RPC.
func (s *Server) Tunnel(stream callhomev1.AgentCallHome_TunnelServer) error {
	identity, err := s.identityResolver.ResolveAgentIdentity(stream.Context())
	if err != nil {
		return status.Error(codes.Unauthenticated, "resolve authenticated Agent identity")
	}
	if identity.TenantUUID == uuid.Nil || identity.SiteID == "" {
		return status.Error(codes.Unauthenticated, "authenticated Agent identity is incomplete")
	}
	message, err := stream.Recv()
	if err != nil {
		return receiveError(err)
	}
	attach := message.GetAttach()
	if attach == nil || attach.GetTunnelId() == "" {
		return status.Error(codes.InvalidArgument, "first tunnel message must contain an attachment")
	}
	sessionID, err := uuid.Parse(attach.GetSessionId())
	if err != nil {
		return status.Error(codes.InvalidArgument, "tunnel session ID is invalid")
	}
	key := SessionKey(identity)
	session, ok := s.registry.Lookup(key)
	if !ok || session.ID() != sessionID {
		return status.Error(codes.FailedPrecondition, "tunnel session is not active on this Maestro replica")
	}
	pending, ok := session.attachTunnel(attach.GetTunnelId(), stream)
	if !ok {
		return status.Error(codes.NotFound, "no pending tunnel matches the attachment")
	}
	if err := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Accepted{Accepted: &callhomev1.TunnelAccepted{TunnelId: attach.GetTunnelId()}},
	}); err != nil {
		pending.close()
		return fmt.Errorf("accept Agent tunnel: %w", err)
	}
	select {
	case <-pending.done:
		return nil
	case <-session.Done():
		return status.Error(codes.Aborted, "Agent session was superseded")
	case <-session.stream.Context().Done():
		return status.Error(codes.Canceled, "Agent session disconnected")
	case <-stream.Context().Done():
		return nil
	}
}

func (s *Server) closeSession(streamContext context.Context, key SessionKey, sessionID uuid.UUID) {
	s.registry.Delete(key, sessionID)
	// Stream cancellation must not prevent the ownership record from expiring.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(streamContext), releaseTimeout)
	defer cancel()
	if err := s.store.Release(ctx, key.TenantUUID, key.SiteID, sessionID, s.replicaID); err != nil {
		s.logger.Error("failed to release Agent session", "error", err)
	}
}

func validateRegistration(registration *callhomev1.RegisterAgent) error {
	switch {
	case registration == nil:
		return errors.New("first Agent message must be registration")
	case registration.GetSiteId() == "":
		return errors.New("site_id is required")
	case len(registration.GetSiteId()) > maxIdentityLength:
		return errors.New("site_id is too long")
	case registration.GetAgentInstanceId() == "":
		return errors.New("agent_instance_id is required")
	case len(registration.GetAgentInstanceId()) > maxIdentityLength:
		return errors.New("agent_instance_id is too long")
	case registration.GetProtocolVersion() != protocolVersion:
		return fmt.Errorf("unsupported protocol version %d", registration.GetProtocolVersion())
	case len(registration.GetCapabilities()) == 0:
		return errors.New("at least one capability is required")
	}
	for _, capability := range registration.GetCapabilities() {
		switch capability {
		case callhomev1.Capability_CAPABILITY_REST,
			callhomev1.Capability_CAPABILITY_GRPC_UNARY,
			callhomev1.Capability_CAPABILITY_SSH_TUNNEL:
		default:
			return fmt.Errorf("unsupported capability %s", capability)
		}
	}
	return nil
}

func sendRegistrationError(
	stream callhomev1.AgentCallHome_ConnectServer,
	code callhomev1.ErrorCode,
	message string,
	retryable bool,
) error {
	if err := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_Registration{
			Registration: &callhomev1.RegistrationResult{
				Result: &callhomev1.RegistrationResult_Error{
					Error: &callhomev1.RelayError{
						Code:      code,
						Message:   message,
						Retryable: retryable,
					},
				},
			},
		},
	}); err != nil {
		return fmt.Errorf("send Agent registration error: %w", err)
	}
	return nil
}

func receiveError(err error) error {
	if errors.Is(err, io.EOF) || status.Code(err) == codes.Canceled {
		return nil
	}
	return fmt.Errorf("receive Agent message: %w", err)
}

func resetTimer(timer *time.Timer, duration time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(duration)
}
