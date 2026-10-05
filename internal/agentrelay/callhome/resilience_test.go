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
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

type memorySessionRepository struct {
	mu         sync.Mutex
	now        time.Time
	leases     map[SessionKey]SessionLease
	generation map[SessionKey]int64
}

func newMemorySessionRepository() *memorySessionRepository {
	return &memorySessionRepository{
		now:        time.Now(),
		leases:     make(map[SessionKey]SessionLease),
		generation: make(map[SessionKey]int64),
	}
}

func (s *memorySessionRepository) Claim(ctx context.Context, params ClaimSessionParams) (SessionLease, error) {
	if err := ctx.Err(); err != nil {
		return SessionLease{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := SessionKey{TenantUUID: params.TenantUUID, SiteID: params.SiteID}
	s.generation[key]++
	lease := SessionLease{
		TenantUUID:        params.TenantUUID,
		SiteID:            params.SiteID,
		AgentInstanceID:   params.AgentInstanceID,
		SessionID:         params.SessionID,
		OwnerReplica:      params.OwnerReplica,
		SessionGeneration: s.generation[key],
		LeaseExpiresAt:    s.now.Add(params.LeaseDuration),
		ConnectedAt:       s.now,
	}
	s.leases[key] = lease
	return lease, nil
}

func (s *memorySessionRepository) Renew(
	ctx context.Context,
	tenantUUID uuid.UUID,
	siteID string,
	sessionID uuid.UUID,
	ownerReplica string,
	leaseDuration time.Duration,
) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := SessionKey{TenantUUID: tenantUUID, SiteID: siteID}
	lease, ok := s.leases[key]
	if !ok || lease.SessionID != sessionID || lease.OwnerReplica != ownerReplica || !lease.LeaseExpiresAt.After(s.now) {
		return time.Time{}, ErrSessionNotFound
	}
	lease.LeaseExpiresAt = s.now.Add(leaseDuration)
	s.leases[key] = lease
	return lease.LeaseExpiresAt, nil
}

func (s *memorySessionRepository) Release(
	ctx context.Context,
	tenantUUID uuid.UUID,
	siteID string,
	sessionID uuid.UUID,
	ownerReplica string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := SessionKey{TenantUUID: tenantUUID, SiteID: siteID}
	lease, ok := s.leases[key]
	if ok && lease.SessionID == sessionID && lease.OwnerReplica == ownerReplica {
		lease.LeaseExpiresAt = s.now
		s.leases[key] = lease
	}
	return nil
}

func (s *memorySessionRepository) Lookup(ctx context.Context, tenantUUID uuid.UUID, siteID string) (SessionLease, error) {
	if err := ctx.Err(); err != nil {
		return SessionLease{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	lease, ok := s.leases[SessionKey{TenantUUID: tenantUUID, SiteID: siteID}]
	if !ok || !lease.LeaseExpiresAt.After(s.now) {
		return SessionLease{}, ErrSessionNotFound
	}
	return lease, nil
}

func (s *memorySessionRepository) advance(duration time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = s.now.Add(duration)
}

type reconnectingCallHomeServer struct {
	callhomev1.UnimplementedAgentCallHomeServer

	mu            sync.Mutex
	sessions      int
	secondHealthy chan struct{}
	secondOnce    sync.Once
}

func (s *reconnectingCallHomeServer) Connect(stream callhomev1.AgentCallHome_ConnectServer) error {
	registration, err := stream.Recv()
	if err != nil {
		return err
	}
	if registration.GetRegister() == nil {
		return errors.New("registration must be first")
	}
	s.mu.Lock()
	s.sessions++
	sessionNumber := s.sessions
	s.mu.Unlock()
	if sendErr := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_Registration{Registration: &callhomev1.RegistrationResult{
			Result: &callhomev1.RegistrationResult_Accepted{Accepted: &callhomev1.RegistrationAccepted{
				SessionId:         uuid.NewString(),
				HeartbeatInterval: durationpb.New(time.Millisecond),
				ProtocolVersion:   protocolVersion,
			}},
		}},
	}); sendErr != nil {
		return sendErr
	}
	heartbeat, err := stream.Recv()
	if err != nil {
		return err
	}
	if sendErr := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_HeartbeatAck{HeartbeatAck: &callhomev1.HeartbeatAck{
			Sequence: heartbeat.GetHeartbeat().GetSequence(),
		}},
	}); sendErr != nil {
		return sendErr
	}
	if sessionNumber == 1 {
		return status.Error(codes.Unavailable, "connection lost")
	}
	s.secondOnce.Do(func() { close(s.secondHealthy) })
	<-stream.Context().Done()
	return nil
}

func TestAgentReconnectsAfterConnectionLoss(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	testServer := &reconnectingCallHomeServer{secondHealthy: make(chan struct{})}
	callhomev1.RegisterAgentCallHomeServer(grpcServer, testServer)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = listener.Close()
	})
	connection, err := grpc.NewClient(
		"passthrough:///call-home-reconnect-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	client, err := NewClient(ClientConfig{
		API:             callhomev1.NewAgentCallHomeClient(connection),
		SiteID:          "site-one",
		AgentInstanceID: "agent-one",
		REST:            fakeRESTExecutor{},
		GRPC:            fakeGRPCExecutor{},
		InitialBackoff:  time.Millisecond,
		MaxBackoff:      10 * time.Millisecond,
		Logger:          slogt.New(t),
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()
	select {
	case <-testServer.secondHealthy:
	case <-t.Context().Done():
		t.Fatal("Agent did not establish a replacement session")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	testServer.mu.Lock()
	defer testServer.mu.Unlock()
	if testServer.sessions != 2 {
		t.Fatalf("Agent sessions = %d, want 2", testServer.sessions)
	}
}

func TestSessionOwnershipMovesToReplacementReplica(t *testing.T) {
	repository := newMemorySessionRepository()
	firstRegistry := NewRegistry()
	secondRegistry := NewRegistry()
	firstServer := newResilienceServer(t, repository, firstRegistry, "replica-one")
	secondServer := newResilienceServer(t, repository, secondRegistry, "replica-two")

	firstCtx, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	firstStream := newFakeConnectStream(firstCtx)
	firstStream.received <- registrationMessage()
	firstDone := make(chan error, 1)
	go func() { firstDone <- firstServer.Connect(firstStream) }()
	firstRegistration := receiveMaestroMessage(t, firstStream).GetRegistration().GetAccepted()
	firstSessionID, err := uuid.Parse(firstRegistration.GetSessionId())
	if err != nil {
		t.Fatalf("parse first session ID: %v", err)
	}

	secondCtx, cancelSecond := context.WithCancel(t.Context())
	secondStream := newFakeConnectStream(secondCtx)
	secondStream.received <- registrationMessage()
	secondDone := make(chan error, 1)
	go func() { secondDone <- secondServer.Connect(secondStream) }()
	secondRegistration := receiveMaestroMessage(t, secondStream).GetRegistration().GetAccepted()
	secondSessionID, err := uuid.Parse(secondRegistration.GetSessionId())
	if err != nil {
		t.Fatalf("parse second session ID: %v", err)
	}

	key := SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}
	lease, err := repository.Lookup(t.Context(), key.TenantUUID, key.SiteID)
	if err != nil {
		t.Fatalf("Lookup() error = %v", err)
	}
	if lease.OwnerReplica != "replica-two" || lease.SessionID != secondSessionID || lease.SessionGeneration != 2 {
		t.Fatalf("replacement lease = %+v", lease)
	}

	firstStream.received <- heartbeatMessage(1)
	if got := status.Code(receiveConnectResult(t, firstDone)); got != codes.Aborted {
		t.Fatalf("superseded Connect status = %s, want Aborted", got)
	}
	if _, ok := firstRegistry.Lookup(key); ok {
		t.Fatal("superseded replica retained the old local session")
	}
	if lease, lookupErr := repository.Lookup(t.Context(), key.TenantUUID, key.SiteID); lookupErr != nil || lease.SessionID == firstSessionID {
		t.Fatalf("old replica release changed replacement lease: lease=%+v error=%v", lease, lookupErr)
	}

	secondStream.received <- heartbeatMessage(1)
	if ack := receiveMaestroMessage(t, secondStream).GetHeartbeatAck(); ack.GetSequence() != 1 {
		t.Fatalf("replacement heartbeat acknowledgement = %+v", ack)
	}
	forwarder := &fakeReplicaForwarder{response: &callhomev1.RelayResponse{
		Result: &callhomev1.RelayResponse_Rest{Rest: &callhomev1.RestResponse{StatusCode: 200}},
	}}
	dispatcher := newTestDispatcher(t, repository, NewRegistry(), "replica-three", forwarder)
	if _, err := dispatcher.REST(t.Context(), key, &callhomev1.RestRequest{Method: "GET", Path: "objects"}); err != nil {
		t.Fatalf("REST() through replacement owner error = %v", err)
	}
	if forwarder.ownerReplica != "replica-two" || forwarder.sessionID != secondSessionID {
		t.Fatalf("replacement route = replica %q session %s", forwarder.ownerReplica, forwarder.sessionID)
	}

	cancelSecond()
	if err := receiveConnectResult(t, secondDone); err != nil {
		t.Fatalf("replacement Connect after cancellation: %v", err)
	}
}

func TestExpiredLeaseIsNotRouted(t *testing.T) {
	repository := newMemorySessionRepository()
	leaseDuration := time.Minute
	_, err := repository.Claim(t.Context(), ClaimSessionParams{
		TenantUUID:      tenant.DefaultTenantUUID,
		SiteID:          "site-one",
		AgentInstanceID: "agent-one",
		SessionID:       uuid.New(),
		OwnerReplica:    "replica-two",
		LeaseDuration:   leaseDuration,
	})
	if err != nil {
		t.Fatalf("Claim() error = %v", err)
	}
	repository.advance(leaseDuration)
	forwarder := &fakeReplicaForwarder{}
	dispatcher := newTestDispatcher(t, repository, NewRegistry(), "replica-one", forwarder)
	_, err = dispatcher.REST(t.Context(), SessionKey{
		TenantUUID: tenant.DefaultTenantUUID,
		SiteID:     "site-one",
	}, &callhomev1.RestRequest{Method: "GET", Path: "objects"})
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("REST() error = %v, want ErrSessionNotFound", err)
	}
	if forwarder.ownerReplica != "" {
		t.Fatalf("expired lease forwarded to %q", forwarder.ownerReplica)
	}
}

func TestCrossReplicaRESTAndGRPCRequestsRemainCorrelated(t *testing.T) {
	fixture := newReplicaTestFixture(t, uuid.Nil)
	type operationResult struct {
		kind string
		err  error
	}
	results := make(chan operationResult, 2)
	go func() {
		response, err := fixture.originDispatcher.REST(t.Context(), fixture.ownerSession.Key(), &callhomev1.RestRequest{
			Method: "GET",
			Path:   "objects",
		})
		if err == nil && response.GetStatusCode() != 200 {
			err = fmt.Errorf("REST status = %d", response.GetStatusCode())
		}
		results <- operationResult{kind: "REST", err: err}
	}()
	go func() {
		response, err := fixture.originDispatcher.GRPC(t.Context(), fixture.ownerSession.Key(), &callhomev1.GrpcRequest{
			Method: "/example.Service/Get",
		})
		if err == nil && string(response.GetPayload()) != "grpc-response" {
			err = fmt.Errorf("gRPC payload = %q", response.GetPayload())
		}
		results <- operationResult{kind: "gRPC", err: err}
	}()

	requestIDs := make(map[string]struct{}, 2)
	for range 2 {
		request := receiveMaestroMessage(t, fixture.ownerStream).GetRequest()
		if request.GetRequestId() == "" {
			t.Fatal("forwarded request has no correlation ID")
		}
		requestIDs[request.GetRequestId()] = struct{}{}
		response := &callhomev1.RelayResponse{RequestId: request.GetRequestId()}
		switch request.GetOperation().(type) {
		case *callhomev1.RelayRequest_Rest:
			response.Result = &callhomev1.RelayResponse_Rest{Rest: &callhomev1.RestResponse{StatusCode: 200}}
		case *callhomev1.RelayRequest_Grpc:
			response.Result = &callhomev1.RelayResponse_Grpc{Grpc: &callhomev1.GrpcResponse{Payload: []byte("grpc-response")}}
		default:
			t.Fatalf("unexpected forwarded operation %T", request.GetOperation())
		}
		if !fixture.ownerSession.complete(response) {
			t.Fatalf("owner session rejected response %q", request.GetRequestId())
		}
	}
	if len(requestIDs) != 2 {
		t.Fatalf("unique correlation IDs = %d, want 2", len(requestIDs))
	}
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatalf("%s operation error = %v", result.kind, result.err)
		}
	}
}

func TestCrossReplicaConcurrentTunnelsRemainIndependent(t *testing.T) {
	fixture := newReplicaTestFixture(t, uuid.Nil)
	const tunnelCount = 2
	type openResult struct {
		index      int
		connection net.Conn
		err        error
	}
	results := make(chan openResult, tunnelCount)
	contexts := make([]context.CancelFunc, tunnelCount)
	for index := range tunnelCount {
		index := index
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		contexts[index] = cancel
		target := fmt.Sprintf("127.0.0.1:%d", 2200+index)
		go func() {
			connection, err := fixture.originDispatcher.OpenTunnel(ctx, fixture.ownerSession.Key(), target)
			results <- openResult{index: index, connection: connection, err: err}
		}()
	}
	t.Cleanup(func() {
		for _, cancel := range contexts {
			cancel()
		}
	})

	agentStreams := make(map[int]*fakeServerTunnelStream, tunnelCount)
	tunnelIDs := make(map[string]struct{}, tunnelCount)
	for range tunnelCount {
		request := receiveMaestroMessage(t, fixture.ownerStream).GetOpenTunnel()
		if request.GetTunnelId() == "" {
			t.Fatal("forwarded tunnel has no ID")
		}
		tunnelIDs[request.GetTunnelId()] = struct{}{}
		var index int
		if _, err := fmt.Sscanf(request.GetTarget(), "127.0.0.1:%d", &index); err != nil {
			t.Fatalf("parse tunnel target %q: %v", request.GetTarget(), err)
		}
		index -= 2200
		streamCtx, cancelStream := context.WithCancel(t.Context())
		t.Cleanup(cancelStream)
		stream := newFakeServerTunnelStream(streamCtx)
		agentStreams[index] = stream
		stream.received <- &callhomev1.TunnelMessage{
			Payload: &callhomev1.TunnelMessage_Attach{Attach: &callhomev1.TunnelAttach{
				SessionId: fixture.ownerSession.ID().String(),
				TunnelId:  request.GetTunnelId(),
			}},
		}
		go func() { _ = fixture.agentServer.Tunnel(stream) }()
		if accepted := (<-stream.sent).GetAccepted(); accepted.GetTunnelId() != request.GetTunnelId() {
			t.Fatalf("accepted tunnel = %q, want %q", accepted.GetTunnelId(), request.GetTunnelId())
		}
		stream.received <- &callhomev1.TunnelMessage{
			Payload: &callhomev1.TunnelMessage_Connected{Connected: &callhomev1.TunnelConnected{}},
		}
	}
	if len(tunnelIDs) != tunnelCount {
		t.Fatalf("unique tunnel IDs = %d, want %d", len(tunnelIDs), tunnelCount)
	}

	connections := make(map[int]net.Conn, tunnelCount)
	for range tunnelCount {
		result := <-results
		if result.err != nil {
			t.Fatalf("OpenTunnel(%d) error = %v", result.index, result.err)
		}
		connections[result.index] = result.connection
	}
	for index := range tunnelCount {
		payload := []byte(fmt.Sprintf("tunnel-%d", index))
		if _, err := connections[index].Write(payload); err != nil {
			t.Fatalf("Write(%d) error = %v", index, err)
		}
		if got := string((<-agentStreams[index].sent).GetData().GetData()); got != string(payload) {
			t.Fatalf("tunnel %d payload = %q, want %q", index, got, payload)
		}
	}
	for index, connection := range connections {
		contexts[index]()
		if err := connection.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Fatalf("Close(%d) error = %v", index, err)
		}
	}
}

func newResilienceServer(
	t *testing.T,
	store SessionStore,
	registry *Registry,
	replicaID string,
) *Server {
	t.Helper()
	server, err := NewServer(ServerConfig{
		Store: store,
		IdentityResolver: IdentityResolverFunc(func(context.Context) (AgentIdentity, error) {
			return AgentIdentity{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}, nil
		}),
		Registry:          registry,
		ReplicaID:         replicaID,
		HeartbeatInterval: 20 * time.Second,
		LeaseDuration:     time.Minute,
		Logger:            slogt.New(t),
	})
	if err != nil {
		t.Fatalf("NewServer() error = %v", err)
	}
	return server
}

func heartbeatMessage(sequence uint64) *callhomev1.AgentMessage {
	return &callhomev1.AgentMessage{
		Payload: &callhomev1.AgentMessage_Heartbeat{Heartbeat: &callhomev1.AgentHeartbeat{
			Sequence: sequence,
			SentAt:   timestamppb.Now(),
		}},
	}
}
