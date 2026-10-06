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
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

type fakeSessionStore struct {
	mu             sync.Mutex
	claims         []ClaimSessionParams
	leaseExpiresAt time.Time
	renewErr       error
	renew          func(context.Context) (time.Time, error)
	renews         int
	releases       int
}

func allCapabilities() []callhomev1.Capability {
	return []callhomev1.Capability{
		callhomev1.Capability_CAPABILITY_REST,
		callhomev1.Capability_CAPABILITY_GRPC_UNARY,
		callhomev1.Capability_CAPABILITY_SSH_TUNNEL,
	}
}

func (s *fakeSessionStore) Claim(_ context.Context, params ClaimSessionParams) (SessionLease, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.claims = append(s.claims, params)
	leaseExpiresAt := s.leaseExpiresAt
	if leaseExpiresAt.IsZero() {
		leaseExpiresAt = time.Now().Add(params.LeaseDuration)
	}
	return SessionLease{
		TenantUUID:        params.TenantUUID,
		SiteID:            params.SiteID,
		AgentInstanceID:   params.AgentInstanceID,
		SessionID:         params.SessionID,
		OwnerReplica:      params.OwnerReplica,
		SessionGeneration: int64(len(s.claims)),
		LeaseExpiresAt:    leaseExpiresAt,
		ConnectedAt:       time.Now(),
	}, nil
}

func (s *fakeSessionStore) Renew(
	ctx context.Context,
	_ uuid.UUID,
	_ string,
	_ uuid.UUID,
	_ string,
	_ time.Duration,
) (time.Time, error) {
	s.mu.Lock()
	s.renews++
	renew := s.renew
	s.mu.Unlock()
	if renew != nil {
		return renew(ctx)
	}
	return time.Now().Add(time.Minute), s.renewErr
}

func (s *fakeSessionStore) Release(context.Context, uuid.UUID, string, uuid.UUID, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.releases++
	return nil
}

type fakeConnectStream struct {
	ctx      context.Context
	received chan *callhomev1.AgentMessage
	sent     chan *callhomev1.MaestroMessage
	sendMu   sync.Mutex
	sendErr  error
	sendGate <-chan struct{}
	sendHit  chan struct{}
}

func newFakeConnectStream(ctx context.Context) *fakeConnectStream {
	return &fakeConnectStream{
		ctx:      ctx,
		received: make(chan *callhomev1.AgentMessage, 4),
		sent:     make(chan *callhomev1.MaestroMessage, 4),
		sendHit:  make(chan struct{}, 4),
	}
}

func (s *fakeConnectStream) Send(message *callhomev1.MaestroMessage) error {
	s.sendMu.Lock()
	sendErr := s.sendErr
	sendGate := s.sendGate
	s.sendMu.Unlock()
	if sendErr != nil {
		return sendErr
	}
	if sendGate != nil {
		s.sendHit <- struct{}{}
		select {
		case <-sendGate:
		case <-s.ctx.Done():
			return status.Error(codes.Canceled, "stream canceled")
		}
	}
	select {
	case s.sent <- message:
		return nil
	case <-s.ctx.Done():
		return status.Error(codes.Canceled, "stream canceled")
	}
}

func (s *fakeConnectStream) setSendError(err error) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.sendErr = err
}

func (s *fakeConnectStream) setSendGate(gate <-chan struct{}) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.sendGate = gate
}

func TestLocalSessionSendHonorsContextWhenStreamBlocks(t *testing.T) {
	stream := newFakeConnectStream(t.Context())
	gate := make(chan struct{})
	stream.setSendGate(gate)
	t.Cleanup(func() { close(gate) })
	session := newLocalSession(SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}, uuid.New(), 1, stream, allCapabilities())
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- session.Send(ctx, &callhomev1.MaestroMessage{})
	}()
	<-stream.sendHit
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Send() error = %v, want context.Canceled", err)
	}
	select {
	case <-session.Done():
	default:
		t.Fatal("blocked send did not make the session unhealthy")
	}
}

func (s *fakeConnectStream) Recv() (*callhomev1.AgentMessage, error) {
	select {
	case message := <-s.received:
		return message, nil
	case <-s.ctx.Done():
		return nil, status.Error(codes.Canceled, "stream canceled")
	}
}

func (s *fakeConnectStream) SetHeader(metadata.MD) error  { return nil }
func (s *fakeConnectStream) SendHeader(metadata.MD) error { return nil }
func (s *fakeConnectStream) SetTrailer(metadata.MD)       {}
func (s *fakeConnectStream) Context() context.Context     { return s.ctx }
func (s *fakeConnectStream) SendMsg(any) error            { return nil }
func (s *fakeConnectStream) RecvMsg(any) error            { return nil }

func TestServerRegistersAndRenewsAgentSession(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	stream := newFakeConnectStream(ctx)
	store := &fakeSessionStore{}
	registry := NewRegistry()
	server := newTestServer(t, store, registry)

	stream.received <- registrationMessage()
	done := make(chan error, 1)
	go func() {
		done <- server.Connect(stream)
	}()

	registration := receiveMaestroMessage(t, stream).GetRegistration().GetAccepted()
	if registration == nil {
		t.Fatal("registration was not accepted")
	}
	if registration.GetProtocolVersion() != protocolVersion {
		t.Fatalf("protocol version = %d, want %d", registration.GetProtocolVersion(), protocolVersion)
	}
	sessionID, err := uuid.Parse(registration.GetSessionId())
	if err != nil {
		t.Fatalf("parse session ID: %v", err)
	}
	key := SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}
	local, ok := registry.Lookup(key)
	if !ok || local.ID() != sessionID {
		t.Fatalf("registry session = %v, %t; want %s", local, ok, sessionID)
	}

	stream.received <- &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Heartbeat{
			Heartbeat: &callhomev1.AgentHeartbeat{
				Sequence: 1,
				SentAt:   timestamppb.Now(),
			},
		},
	}
	heartbeat := receiveMaestroMessage(t, stream).GetHeartbeatAck()
	if heartbeat == nil || heartbeat.GetSequence() != 1 {
		t.Fatalf("heartbeat acknowledgement = %+v, want sequence 1", heartbeat)
	}

	responseDone := make(chan *callhomev1.RelayResponse, 1)
	responseErrors := make(chan error, 1)
	go func() {
		response, dispatchErr := local.dispatch(t.Context(), &callhomev1.RelayRequest{
			RequestId: "request-one",
			Deadline:  timestamppb.New(time.Now().Add(time.Minute)),
			Operation: &callhomev1.RelayRequest_Rest{Rest: &callhomev1.RestRequest{
				Method: "GET",
				Path:   "objects",
			}},
		})
		responseDone <- response
		responseErrors <- dispatchErr
	}()
	if request := receiveMaestroMessage(t, stream).GetRequest(); request.GetRequestId() != "request-one" {
		t.Fatalf("dispatched request ID = %q, want request-one", request.GetRequestId())
	}
	stream.received <- &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Response{Response: &callhomev1.RelayResponse{
			RequestId: "request-one",
			Result: &callhomev1.RelayResponse_Rest{Rest: &callhomev1.RestResponse{
				StatusCode: 200,
			}},
		}},
	}
	if response := <-responseDone; response.GetRest().GetStatusCode() != 200 {
		t.Fatalf("dispatched response = %+v, want REST status 200", response)
	}
	if err := <-responseErrors; err != nil {
		t.Fatalf("dispatch error = %v", err)
	}

	cancel()
	if err := receiveConnectResult(t, done); err != nil {
		t.Fatalf("Connect after client cancellation: %v", err)
	}
	if _, ok := registry.Lookup(key); ok {
		t.Fatal("registry retained disconnected session")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.claims) != 1 || store.renews != 1 || store.releases != 1 {
		t.Fatalf("store calls: claims=%d renews=%d releases=%d, want 1 each", len(store.claims), store.renews, store.releases)
	}
}

func TestServerRejectsMessageBeforeRegistration(t *testing.T) {
	stream := newFakeConnectStream(t.Context())
	store := &fakeSessionStore{}
	server := newTestServer(t, store, NewRegistry())
	stream.received <- &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Heartbeat{
			Heartbeat: &callhomev1.AgentHeartbeat{Sequence: 1, SentAt: timestamppb.Now()},
		},
	}

	if err := server.Connect(stream); err != nil {
		t.Fatalf("Connect invalid registration: %v", err)
	}
	registration := receiveMaestroMessage(t, stream).GetRegistration()
	if registration.GetError().GetCode() != callhomev1.ErrorCode_ERROR_CODE_INVALID_REQUEST {
		t.Fatalf("registration error = %+v, want invalid request", registration.GetError())
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.claims) != 0 {
		t.Fatalf("store claims = %d, want 0", len(store.claims))
	}
}

func TestServerRejectsSiteThatDoesNotMatchAuthenticatedIdentity(t *testing.T) {
	stream := newFakeConnectStream(t.Context())
	store := &fakeSessionStore{}
	server := newTestServer(t, store, NewRegistry())
	message := registrationMessage()
	message.GetRegister().SiteId = "different-site"
	stream.received <- message

	if got := status.Code(server.Connect(stream)); got != codes.PermissionDenied {
		t.Fatalf("Connect status = %s, want %s", got, codes.PermissionDenied)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.claims) != 0 {
		t.Fatalf("store claims = %d, want 0", len(store.claims))
	}
}

func TestServerEndsStreamWhenLeaseOwnershipIsLost(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream := newFakeConnectStream(ctx)
	store := &fakeSessionStore{renewErr: ErrSessionNotFound}
	server := newTestServer(t, store, NewRegistry())
	stream.received <- registrationMessage()
	stream.received <- &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Heartbeat{
			Heartbeat: &callhomev1.AgentHeartbeat{Sequence: 1, SentAt: timestamppb.Now()},
		},
	}

	done := make(chan error, 1)
	go func() {
		done <- server.Connect(stream)
	}()
	_ = receiveMaestroMessage(t, stream)
	if got := status.Code(receiveConnectResult(t, done)); got != codes.Aborted {
		t.Fatalf("Connect status = %s, want %s", got, codes.Aborted)
	}
}

func TestServerRejectsOlderClaimThatFinishesRegistrationLate(t *testing.T) {
	store := newInterleavedClaimStore()
	registry := NewRegistry()
	server := newTestServer(t, store, registry)
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	firstStream := newFakeConnectStream(firstCtx)
	firstStream.received <- registrationMessage()
	firstDone := make(chan error, 1)
	go func() {
		firstDone <- server.Connect(firstStream)
	}()
	select {
	case <-store.firstClaimReady:
	case connectErr := <-firstDone:
		t.Fatalf("first Connect returned before its claim was released: %v", connectErr)
	}

	secondCtx, cancelSecond := context.WithCancel(t.Context())
	secondStream := newFakeConnectStream(secondCtx)
	secondStream.received <- registrationMessage()
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- server.Connect(secondStream)
	}()
	secondRegistration := receiveMaestroMessage(t, secondStream).GetRegistration().GetAccepted()
	secondSessionID, err := uuid.Parse(secondRegistration.GetSessionId())
	if err != nil {
		t.Fatalf("parse second session ID: %v", err)
	}
	key := SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}
	secondSession, ok := registry.Lookup(key)
	if !ok || secondSession.ID() != secondSessionID {
		t.Fatalf("registry session = %v, %t; want newer session %s", secondSession, ok, secondSessionID)
	}
	waitForLocalSessionWriter(t, secondSession, secondStream)

	close(store.finishFirstClaim)
	if got := status.Code(receiveConnectResult(t, firstDone)); got != codes.Aborted {
		t.Fatalf("first Connect status = %s, want %s", got, codes.Aborted)
	}
	current, ok := registry.Lookup(key)
	if !ok || current.ID() != secondSessionID {
		t.Fatalf("registry session = %v, %t; want newer session %s", current, ok, secondSessionID)
	}
	select {
	case <-current.Done():
		t.Fatal("older claim superseded the newer local session")
	default:
	}

	cancelSecond()
	if err := receiveConnectResult(t, secondDone); err != nil {
		t.Fatalf("second Connect after cancellation: %v", err)
	}
}

func TestServerBoundsDelayedRenewalByLeaseExpiration(t *testing.T) {
	renewStarted := make(chan struct{})
	store := &fakeSessionStore{
		renew: func(ctx context.Context) (time.Time, error) {
			close(renewStarted)
			<-ctx.Done()
			return time.Time{}, ctx.Err()
		},
	}
	stream := newFakeConnectStream(t.Context())
	server, err := NewServer(ServerConfig{
		Store: store,
		IdentityResolver: IdentityResolverFunc(func(context.Context) (AgentIdentity, error) {
			return AgentIdentity{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}, nil
		}),
		Registry:          NewRegistry(),
		ReplicaID:         "replica-one",
		HeartbeatInterval: 10 * time.Millisecond,
		LeaseDuration:     50 * time.Millisecond,
		Logger:            slogt.New(t),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	stream.received <- registrationMessage()
	stream.received <- &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Heartbeat{
			Heartbeat: &callhomev1.AgentHeartbeat{Sequence: 1, SentAt: timestamppb.Now()},
		},
	}
	done := make(chan error, 1)
	go func() {
		done <- server.Connect(stream)
	}()
	_ = receiveMaestroMessage(t, stream)
	select {
	case <-renewStarted:
	case connectErr := <-done:
		t.Fatalf("Connect returned before renewal started: %v", connectErr)
	}
	if got := status.Code(receiveConnectResult(t, done)); got != codes.DeadlineExceeded {
		t.Fatalf("Connect status = %s, want %s", got, codes.DeadlineExceeded)
	}
}

func TestServerDoesNotCompareDatabaseDeadlineWithReplicaClock(t *testing.T) {
	store := &fakeSessionStore{
		leaseExpiresAt: time.Now().Add(-time.Hour),
		renew: func(ctx context.Context) (time.Time, error) {
			if err := ctx.Err(); err != nil {
				return time.Time{}, err
			}
			return time.Now().Add(time.Minute), nil
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	stream := newFakeConnectStream(ctx)
	server := newTestServer(t, store, NewRegistry())
	stream.received <- registrationMessage()
	stream.received <- &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Heartbeat{
			Heartbeat: &callhomev1.AgentHeartbeat{Sequence: 1, SentAt: timestamppb.Now()},
		},
	}
	done := make(chan error, 1)
	go func() {
		done <- server.Connect(stream)
	}()
	_ = receiveMaestroMessage(t, stream)
	if heartbeat := receiveMaestroMessage(t, stream).GetHeartbeatAck(); heartbeat.GetSequence() != 1 {
		t.Fatalf("heartbeat acknowledgement = %+v, want sequence 1", heartbeat)
	}
	cancel()
	if err := receiveConnectResult(t, done); err != nil {
		t.Fatalf("Connect after client cancellation: %v", err)
	}
}

func TestRegistrySupersedesOlderLocalSession(t *testing.T) {
	registry := NewRegistry()
	key := SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}
	first := newLocalSession(key, uuid.New(), 1, newFakeConnectStream(t.Context()), allCapabilities())
	second := newLocalSession(key, uuid.New(), 2, newFakeConnectStream(t.Context()), allCapabilities())
	if !registry.Register(first) {
		t.Fatal("first session was not registered")
	}
	if !registry.Register(second) {
		t.Fatal("replacement session was not registered")
	}

	select {
	case <-first.Done():
	default:
		t.Fatal("older local session was not superseded")
	}
	got, ok := registry.Lookup(key)
	if !ok || got != second {
		t.Fatalf("registry session = %v, %t; want replacement", got, ok)
	}
	registry.Delete(key, first.ID())
	if got, ok := registry.Lookup(key); !ok || got != second {
		t.Fatal("stale delete removed replacement session")
	}
}

type interleavedClaimStore struct {
	mu               sync.Mutex
	claims           int64
	firstClaimReady  chan struct{}
	finishFirstClaim chan struct{}
}

func newInterleavedClaimStore() *interleavedClaimStore {
	return &interleavedClaimStore{
		firstClaimReady:  make(chan struct{}),
		finishFirstClaim: make(chan struct{}),
	}
}

func (s *interleavedClaimStore) Claim(_ context.Context, params ClaimSessionParams) (SessionLease, error) {
	s.mu.Lock()
	s.claims++
	generation := s.claims
	s.mu.Unlock()
	if generation == 1 {
		close(s.firstClaimReady)
		<-s.finishFirstClaim
	}
	return SessionLease{
		TenantUUID:        params.TenantUUID,
		SiteID:            params.SiteID,
		AgentInstanceID:   params.AgentInstanceID,
		SessionID:         params.SessionID,
		OwnerReplica:      params.OwnerReplica,
		SessionGeneration: generation,
		LeaseExpiresAt:    time.Now().Add(params.LeaseDuration),
		ConnectedAt:       time.Now(),
	}, nil
}

func (*interleavedClaimStore) Renew(context.Context, uuid.UUID, string, uuid.UUID, string, time.Duration) (time.Time, error) {
	return time.Now().Add(time.Minute), nil
}

func (*interleavedClaimStore) Release(context.Context, uuid.UUID, string, uuid.UUID, string) error {
	return nil
}

func newTestServer(t *testing.T, store SessionStore, registry *Registry) *Server {
	t.Helper()
	server, err := NewServer(ServerConfig{
		Store: store,
		IdentityResolver: IdentityResolverFunc(func(context.Context) (AgentIdentity, error) {
			return AgentIdentity{
				TenantUUID: tenant.DefaultTenantUUID,
				SiteID:     "site-one",
			}, nil
		}),
		Registry:          registry,
		ReplicaID:         "replica-one",
		HeartbeatInterval: 20 * time.Second,
		LeaseDuration:     time.Minute,
		Logger:            slogt.New(t),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	return server
}

func registrationMessage() *callhomev1.AgentMessage {
	return &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Register{
			Register: &callhomev1.RegisterAgent{
				SiteId:          "site-one",
				AgentInstanceId: "agent-one",
				ProtocolVersion: protocolVersion,
				Capabilities: []callhomev1.Capability{
					callhomev1.Capability_CAPABILITY_REST,
					callhomev1.Capability_CAPABILITY_GRPC_UNARY,
				},
			},
		},
	}
}

func receiveMaestroMessage(t *testing.T, stream *fakeConnectStream) *callhomev1.MaestroMessage {
	t.Helper()
	select {
	case message := <-stream.sent:
		return message
	case <-t.Context().Done():
		t.Fatal("timed out waiting for Maestro message")
		return nil
	}
}

func waitForLocalSessionWriter(t *testing.T, session *LocalSession, stream *fakeConnectStream) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		done <- session.Send(t.Context(), &callhomev1.MaestroMessage{})
	}()
	receiveMaestroMessage(t, stream)
	if err := <-done; err != nil {
		t.Fatalf("wait for local session writer: %v", err)
	}
}

func receiveConnectResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-t.Context().Done():
		t.Fatal("timed out waiting for Connect to return")
		return nil
	}
}
