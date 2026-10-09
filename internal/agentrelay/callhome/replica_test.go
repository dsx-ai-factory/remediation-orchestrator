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
	"io"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

type allowReplicaAuthorizer struct{}

func (allowReplicaAuthorizer) AuthorizeReplica(context.Context) error { return nil }

type denyReplicaAuthorizer struct{}

func (denyReplicaAuthorizer) AuthorizeReplica(context.Context) error {
	return errors.New("unauthorized")
}

type staticReplicaResolver struct {
	wantReplica string
	client      callhomev1.MaestroReplicaRelayClient
}

func (r staticReplicaResolver) ResolveReplica(_ context.Context, replica string) (callhomev1.MaestroReplicaRelayClient, error) {
	if replica != r.wantReplica {
		return nil, errors.New("unexpected replica")
	}
	return r.client, nil
}

type replicaTestFixture struct {
	originDispatcher *Dispatcher
	ownerDispatcher  *Dispatcher
	ownerSession     *LocalSession
	ownerStream      *fakeConnectStream
	agentServer      *Server
}

func TestReplicaServerRejectsUnauthorizedCaller(t *testing.T) {
	dispatcher := newTestDispatcher(t, fakeSessionLookup{}, NewRegistry(), "replica-one", &fakeReplicaForwarder{})
	server, err := RegisterReplicaServer(grpc.NewServer(), ReplicaServerConfig{
		Dispatcher: dispatcher,
		Authorizer: denyReplicaAuthorizer{},
	})
	if err != nil {
		t.Fatalf("RegisterReplicaServer() error = %v", err)
	}
	_, err = server.Relay(t.Context(), &callhomev1.ReplicaRelayRequest{})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Relay() status = %s, want PermissionDenied", status.Code(err))
	}
}

func TestRegisterReplicaServerRejectsMissingRegistrar(t *testing.T) {
	dispatcher := newTestDispatcher(t, fakeSessionLookup{}, NewRegistry(), "replica-one", &fakeReplicaForwarder{})
	_, err := RegisterReplicaServer(nil, ReplicaServerConfig{
		Dispatcher: dispatcher,
		Authorizer: allowReplicaAuthorizer{},
	})
	if err == nil {
		t.Fatal("RegisterReplicaServer() error = nil")
	}
}

func TestReplicaForwarderRelaysRequestToOwningReplica(t *testing.T) {
	fixture := newReplicaTestFixture(t, uuid.Nil)
	type result struct {
		response *callhomev1.RestResponse
		err      error
	}
	done := make(chan result, 1)
	go func() {
		response, err := fixture.originDispatcher.REST(t.Context(), fixture.ownerSession.Key(), &callhomev1.RestRequest{
			Method: "GET",
			Path:   "objects/object-one",
		})
		done <- result{response: response, err: err}
	}()

	request := receiveMaestroMessage(t, fixture.ownerStream).GetRequest()
	if request.GetRequestId() == "" {
		t.Fatal("forwarded request has no correlation ID")
	}
	if !fixture.ownerSession.complete(&callhomev1.RelayResponse{
		RequestId: request.GetRequestId(),
		Result: &callhomev1.RelayResponse_Rest{Rest: &callhomev1.RestResponse{
			StatusCode: 200,
			BodyJson:   []byte(`{"id":"object-one"}`),
		}},
	}) {
		t.Fatal("owner session did not accept forwarded response")
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("REST() error = %v", got.err)
	}
	if got.response.GetStatusCode() != 200 {
		t.Fatalf("REST() status = %d, want 200", got.response.GetStatusCode())
	}
}

func TestReplicaForwarderRejectsStaleSessionRoute(t *testing.T) {
	staleSessionID := uuid.New()
	fixture := newReplicaTestFixture(t, staleSessionID)
	_, err := fixture.originDispatcher.REST(t.Context(), fixture.ownerSession.Key(), &callhomev1.RestRequest{
		Method: "GET",
		Path:   "objects",
	})
	if !errors.Is(err, ErrExpectedSessionMismatch) {
		t.Fatalf("REST() error = %v, want ErrExpectedSessionMismatch", err)
	}
	select {
	case message := <-fixture.ownerStream.sent:
		t.Fatalf("stale route dispatched message %+v", message)
	default:
	}
}

func TestReplicaForwarderPreservesUnsupportedCapability(t *testing.T) {
	fixture := newReplicaTestFixture(t, uuid.Nil)
	fixture.ownerSession.capability = map[callhomev1.Capability]struct{}{
		callhomev1.Capability_CAPABILITY_REST: {},
	}
	_, err := fixture.originDispatcher.GRPC(t.Context(), fixture.ownerSession.Key(), &callhomev1.GrpcRequest{
		Method: "/example.Service/Get",
	})
	if !errors.Is(err, ErrCapabilityUnavailable) {
		t.Fatalf("GRPC() error = %v, want ErrCapabilityUnavailable", err)
	}
}

func TestReplicaForwarderBridgesAgentTunnelAndPropagatesSessionCancellation(t *testing.T) {
	fixture := newReplicaTestFixture(t, uuid.Nil)
	sessionCtx, cancelSession := context.WithTimeout(t.Context(), time.Minute)
	defer cancelSession()
	type result struct {
		connection net.Conn
		err        error
	}
	opened := make(chan result, 1)
	go func() {
		connection, err := fixture.originDispatcher.OpenTunnel(sessionCtx, fixture.ownerSession.Key(), "127.0.0.1:22")
		opened <- result{connection: connection, err: err}
	}()

	request := receiveMaestroMessage(t, fixture.ownerStream).GetOpenTunnel()
	if request.GetTunnelId() == "" {
		t.Fatal("forwarded tunnel produced no Agent tunnel ID")
	}
	agentTunnelCtx, cancelAgentTunnel := context.WithCancel(t.Context())
	defer cancelAgentTunnel()
	agentTunnel := newFakeServerTunnelStream(agentTunnelCtx)
	agentTunnel.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Attach{Attach: &callhomev1.TunnelAttach{
			SessionId: fixture.ownerSession.ID().String(),
			TunnelId:  request.GetTunnelId(),
		}},
	}
	agentTunnelDone := make(chan error, 1)
	go func() { agentTunnelDone <- fixture.agentServer.Tunnel(agentTunnel) }()
	if accepted := (<-agentTunnel.sent).GetAccepted(); accepted.GetTunnelId() != request.GetTunnelId() {
		t.Fatalf("accepted Agent tunnel = %q, want %q", accepted.GetTunnelId(), request.GetTunnelId())
	}
	agentTunnel.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Connected{Connected: &callhomev1.TunnelConnected{}},
	}
	openResult := <-opened
	if openResult.err != nil {
		t.Fatalf("OpenTunnel() error = %v", openResult.err)
	}
	connection := openResult.connection

	if _, err := connection.Write([]byte("request")); err != nil {
		t.Fatalf("Write() error = %v", err)
	}
	if got := string((<-agentTunnel.sent).GetData().GetData()); got != "request" {
		t.Fatalf("Agent tunnel received = %q, want request", got)
	}
	agentTunnel.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Data{Data: &callhomev1.TunnelData{Data: []byte("response")}},
	}
	buffer := make([]byte, len("response"))
	if _, err := io.ReadFull(connection, buffer); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}
	if string(buffer) != "response" {
		t.Fatalf("forwarded tunnel returned = %q, want response", buffer)
	}
	agentTunnel.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_CloseWrite{CloseWrite: &callhomev1.TunnelCloseWrite{}},
	}
	if _, err := connection.Read(buffer[:1]); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() after half-close error = %v, want EOF", err)
	}
	cancelSession()
	callHomeConnection := connection.(interface{ Done() <-chan struct{} })
	closedCtx, cancelWait := context.WithTimeout(t.Context(), time.Second)
	defer cancelWait()
	select {
	case <-callHomeConnection.Done():
	case <-closedCtx.Done():
		t.Fatal("session cancellation did not close forwarded tunnel")
	}
	if _, err := connection.Write([]byte("after cancellation")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Write() after session cancellation error = %v, want net.ErrClosed", err)
	}
	if err := <-agentTunnelDone; err != nil {
		t.Fatalf("Agent Tunnel() error = %v", err)
	}
}

func newReplicaTestFixture(t *testing.T, originSessionOverride uuid.UUID) replicaTestFixture {
	t.Helper()
	const ownerGeneration int64 = 1
	key := SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}
	ownerStream := newFakeConnectStream(t.Context())
	ownerSession := newLocalSession(key, uuid.New(), ownerGeneration, ownerStream, allCapabilities())
	ownerRegistry := NewRegistry()
	ownerRegistry.Register(ownerSession)
	ownerLease := SessionLease{
		TenantUUID:        key.TenantUUID,
		SiteID:            key.SiteID,
		SessionID:         ownerSession.ID(),
		OwnerReplica:      "replica-two",
		SessionGeneration: ownerGeneration,
	}
	ownerDispatcher := newTestDispatcher(t, fakeSessionLookup{lease: ownerLease}, ownerRegistry, "replica-two", &fakeReplicaForwarder{})
	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	_, err := RegisterReplicaServer(grpcServer, ReplicaServerConfig{
		Dispatcher: ownerDispatcher,
		Authorizer: allowReplicaAuthorizer{},
	})
	if err != nil {
		t.Fatalf("RegisterReplicaServer() error = %v", err)
	}
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		listener.Close()
	})
	connection, err := grpc.NewClient(
		"passthrough:///replica-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}
	t.Cleanup(func() { connection.Close() })
	forwarder, err := NewGRPCReplicaForwarder(staticReplicaResolver{
		wantReplica: "replica-two",
		client:      callhomev1.NewMaestroReplicaRelayClient(connection),
	})
	if err != nil {
		t.Fatalf("NewGRPCReplicaForwarder() error = %v", err)
	}
	originLease := ownerLease
	if originSessionOverride != uuid.Nil {
		originLease.SessionID = originSessionOverride
	}
	originDispatcher := newTestDispatcher(t, fakeSessionLookup{lease: originLease}, NewRegistry(), "replica-one", forwarder)
	return replicaTestFixture{
		originDispatcher: originDispatcher,
		ownerDispatcher:  ownerDispatcher,
		ownerSession:     ownerSession,
		ownerStream:      ownerStream,
		agentServer:      newTestServer(t, &fakeSessionStore{}, ownerRegistry),
	}
}

func newTestDispatcher(t *testing.T, store SessionLookup, registry *Registry, replicaID string, forwarder ReplicaForwarder) *Dispatcher {
	t.Helper()
	dispatcher, err := NewDispatcher(DispatcherConfig{
		Store:          store,
		Registry:       registry,
		Forwarder:      forwarder,
		ReplicaID:      replicaID,
		DefaultTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() error = %v", err)
	}
	return dispatcher
}
