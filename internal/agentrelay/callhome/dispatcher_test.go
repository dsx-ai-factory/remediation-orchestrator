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
	"google.golang.org/grpc/metadata"

	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

type fakeSessionLookup struct {
	lease SessionLease
	err   error
}

func (s fakeSessionLookup) Lookup(context.Context, uuid.UUID, string) (SessionLease, error) {
	return s.lease, s.err
}

type fakeReplicaForwarder struct {
	ownerReplica string
	key          SessionKey
	sessionID    uuid.UUID
	response     *callhomev1.RelayResponse
	err          error
}

func (f *fakeReplicaForwarder) Relay(_ context.Context, ownerReplica string, key SessionKey, sessionID uuid.UUID, _ *callhomev1.RelayRequest) (*callhomev1.RelayResponse, error) {
	f.ownerReplica = ownerReplica
	f.key = key
	f.sessionID = sessionID
	return f.response, f.err
}

func (f *fakeReplicaForwarder) OpenTunnel(context.Context, time.Time, string, SessionKey, uuid.UUID, string) (net.Conn, error) {
	return nil, errors.New("unexpected forwarded tunnel")
}

func TestDispatcherRoutesRESTThroughLocalSession(t *testing.T) {
	dispatcher, session, stream, _ := newDispatcherFixture(t, "replica-one")
	type result struct {
		response *callhomev1.RestResponse
		err      error
	}
	done := make(chan result, 1)
	go func() {
		response, err := dispatcher.REST(t.Context(), session.Key(), &callhomev1.RestRequest{
			Method: "GET",
			Path:   "objects/object-one",
		})
		done <- result{response: response, err: err}
	}()

	request := receiveMaestroMessage(t, stream).GetRequest()
	if request.GetRequestId() == "" || request.GetDeadline() == nil {
		t.Fatalf("dispatched request = %+v, want correlation ID and deadline", request)
	}
	if !session.complete(&callhomev1.RelayResponse{
		RequestId: request.GetRequestId(),
		Result: &callhomev1.RelayResponse_Rest{Rest: &callhomev1.RestResponse{
			StatusCode: 200,
			BodyJson:   []byte(`{"id":"object-one"}`),
		}},
	}) {
		t.Fatal("session did not accept the correlated response")
	}

	got := <-done
	if got.err != nil {
		t.Fatalf("REST() error = %v", got.err)
	}
	if got.response.GetStatusCode() != 200 || string(got.response.GetBodyJson()) != `{"id":"object-one"}` {
		t.Fatalf("REST() response = %+v", got.response)
	}
}

func TestDispatcherForwardsToRemoteOwner(t *testing.T) {
	dispatcher, session, _, forwarder := newDispatcherFixture(t, "replica-two")
	forwarder.response = &callhomev1.RelayResponse{
		Result: &callhomev1.RelayResponse_Grpc{Grpc: &callhomev1.GrpcResponse{Payload: []byte("response")}},
	}
	response, err := dispatcher.GRPC(t.Context(), session.Key(), &callhomev1.GrpcRequest{Method: "/example.Service/Get"})
	if err != nil {
		t.Fatalf("GRPC() error = %v", err)
	}
	if string(response.GetPayload()) != "response" {
		t.Fatalf("GRPC() payload = %q, want response", response.GetPayload())
	}
	if forwarder.ownerReplica != "replica-two" || forwarder.sessionID != session.ID() || forwarder.key != session.Key() {
		t.Fatalf("forwarded route = replica %q, session %s, key %+v", forwarder.ownerReplica, forwarder.sessionID, forwarder.key)
	}
}

func TestDispatcherWrapsSessionLookupFailure(t *testing.T) {
	dispatcher, session, _, _ := newDispatcherFixture(t, "replica-one")
	lookupErr := errors.New("test session lookup failure")
	dispatcher.store = fakeSessionLookup{err: lookupErr}
	_, err := dispatcher.REST(t.Context(), session.Key(), &callhomev1.RestRequest{Method: "GET", Path: "objects"})
	if !errors.Is(err, lookupErr) || err == lookupErr {
		t.Fatalf("REST() error = %v, want wrapped session lookup failure", err)
	}
}

func TestReceiveInitialTunnelMessageWrapsStreamFailure(t *testing.T) {
	streamCtx, cancelStream := context.WithCancel(t.Context())
	cancelStream()
	_, err := receiveInitialTunnelMessage(t.Context(), newFakeServerTunnelStream(streamCtx), newPendingTunnel().close)
	if !errors.Is(err, context.Canceled) || err == context.Canceled {
		t.Fatalf("receiveInitialTunnelMessage() error = %v, want wrapped context.Canceled", err)
	}
}

func TestDispatcherCancelsInflightRequest(t *testing.T) {
	dispatcher, session, stream, _ := newDispatcherFixture(t, "replica-one")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := dispatcher.REST(ctx, session.Key(), &callhomev1.RestRequest{Method: "GET", Path: "objects"})
		done <- err
	}()
	request := receiveMaestroMessage(t, stream).GetRequest()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("REST() error = %v, want context.Canceled", err)
	}
	cancellation := receiveMaestroMessage(t, stream).GetCancel()
	if cancellation.GetRequestId() != request.GetRequestId() {
		t.Fatalf("canceled request = %q, want %q", cancellation.GetRequestId(), request.GetRequestId())
	}
}

func TestDispatcherReportsRequestCancellationSendFailure(t *testing.T) {
	dispatcher, session, stream, _ := newDispatcherFixture(t, "replica-one")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := dispatcher.REST(ctx, session.Key(), &callhomev1.RestRequest{Method: "GET", Path: "objects"})
		done <- err
	}()
	receiveMaestroMessage(t, stream)
	waitForLocalSessionWriter(t, session, stream)
	sendErr := errors.New("test cancellation send failure")
	stream.setSendError(sendErr)
	cancel()
	err := <-done
	if !errors.Is(err, context.Canceled) || !errors.Is(err, sendErr) {
		t.Fatalf("REST() error = %v, want context.Canceled joined with send failure", err)
	}
}

func TestDispatcherReportsTunnelCancellationSendFailure(t *testing.T) {
	dispatcher, session, stream, _ := newDispatcherFixture(t, "replica-one")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := dispatcher.OpenTunnel(ctx, session.Key(), "127.0.0.1:22")
		done <- err
	}()
	receiveMaestroMessage(t, stream)
	waitForLocalSessionWriter(t, session, stream)
	sendErr := errors.New("test tunnel cancellation send failure")
	stream.setSendError(sendErr)
	cancel()
	err := <-done
	if !errors.Is(err, context.Canceled) || !errors.Is(err, sendErr) {
		t.Fatalf("OpenTunnel() error = %v, want context.Canceled joined with send failure", err)
	}
}

func TestDispatcherRejectsUnboundedTunnelSession(t *testing.T) {
	dispatcher, session, stream, _ := newDispatcherFixture(t, "replica-one")
	_, err := dispatcher.OpenTunnel(t.Context(), session.Key(), "127.0.0.1:22")
	if !errors.Is(err, errTunnelSessionDeadlineRequired) {
		t.Fatalf("OpenTunnel() error = %v, want errTunnelSessionDeadlineRequired", err)
	}
	select {
	case message := <-stream.sent:
		t.Fatalf("OpenTunnel() sent message %+v for an unbounded session", message)
	default:
	}
}

func TestDispatcherOpensAgentInitiatedTunnel(t *testing.T) {
	dispatcher, session, connectStream, _ := newDispatcherFixture(t, "replica-one")
	server := newTestServer(t, &fakeSessionStore{}, dispatcher.registry)
	sessionCtx, cancelSession := context.WithTimeout(t.Context(), time.Minute)
	defer cancelSession()
	type result struct {
		connection net.Conn
		err        error
	}
	opened := make(chan result, 1)
	go func() {
		connection, err := dispatcher.OpenTunnel(sessionCtx, session.Key(), "127.0.0.1:22")
		opened <- result{connection: connection, err: err}
	}()
	request := receiveMaestroMessage(t, connectStream).GetOpenTunnel()
	if request.GetTunnelId() == "" {
		t.Fatal("OpenTunnel() sent no tunnel ID")
	}

	tunnelCtx, cancelTunnel := context.WithCancel(t.Context())
	defer cancelTunnel()
	tunnelStream := newFakeServerTunnelStream(tunnelCtx)
	tunnelStream.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Attach{Attach: &callhomev1.TunnelAttach{
			SessionId: session.ID().String(),
			TunnelId:  request.GetTunnelId(),
		}},
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Tunnel(tunnelStream) }()
	if accepted := (<-tunnelStream.sent).GetAccepted(); accepted.GetTunnelId() != request.GetTunnelId() {
		t.Fatalf("accepted tunnel = %q, want %q", accepted.GetTunnelId(), request.GetTunnelId())
	}
	tunnelStream.received <- &callhomev1.TunnelMessage{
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
	if got := string((<-tunnelStream.sent).GetData().GetData()); got != "request" {
		t.Fatalf("tunnel write = %q, want request", got)
	}
	tunnelStream.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Data{Data: &callhomev1.TunnelData{Data: []byte("response")}},
	}
	buffer := make([]byte, len("response"))
	if _, err := io.ReadFull(connection, buffer); err != nil {
		t.Fatalf("ReadFull() error = %v", err)
	}
	if string(buffer) != "response" {
		t.Fatalf("tunnel read = %q, want response", buffer)
	}
	tunnelStream.received <- &callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_CloseWrite{CloseWrite: &callhomev1.TunnelCloseWrite{}},
	}
	if _, err := connection.Read(buffer[:1]); !errors.Is(err, io.EOF) {
		t.Fatalf("Read() after Agent half-close error = %v, want EOF", err)
	}
	cancelSession()
	callHomeConnection := connection.(interface{ Done() <-chan struct{} })
	closedCtx, cancelWait := context.WithTimeout(t.Context(), time.Second)
	defer cancelWait()
	select {
	case <-callHomeConnection.Done():
	case <-closedCtx.Done():
		t.Fatal("session cancellation did not close tunnel")
	}
	if _, err := connection.Write([]byte("after cancellation")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Write() after session cancellation error = %v, want net.ErrClosed", err)
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("Tunnel() error = %v", err)
	}
}

func newDispatcherFixture(t *testing.T, ownerReplica string) (*Dispatcher, *LocalSession, *fakeConnectStream, *fakeReplicaForwarder) {
	t.Helper()
	key := SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}
	stream := newFakeConnectStream(t.Context())
	session := newLocalSession(key, uuid.New(), 1, stream, allCapabilities())
	registry := NewRegistry()
	registry.Register(session)
	forwarder := &fakeReplicaForwarder{}
	dispatcher, err := NewDispatcher(DispatcherConfig{
		Store: fakeSessionLookup{lease: SessionLease{
			TenantUUID:   key.TenantUUID,
			SiteID:       key.SiteID,
			SessionID:    session.ID(),
			OwnerReplica: ownerReplica,
		}},
		Registry:       registry,
		Forwarder:      forwarder,
		ReplicaID:      "replica-one",
		DefaultTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("NewDispatcher() error = %v", err)
	}
	return dispatcher, session, stream, forwarder
}

func TestDispatcherRejectsUnregisteredCapability(t *testing.T) {
	key := SessionKey{TenantUUID: tenant.DefaultTenantUUID, SiteID: "site-one"}
	stream := newFakeConnectStream(t.Context())
	session := newLocalSession(key, uuid.New(), 1, stream, []callhomev1.Capability{callhomev1.Capability_CAPABILITY_REST})
	registry := NewRegistry()
	registry.Register(session)
	dispatcher, err := NewDispatcher(DispatcherConfig{
		Store: fakeSessionLookup{lease: SessionLease{
			TenantUUID:   key.TenantUUID,
			SiteID:       key.SiteID,
			SessionID:    session.ID(),
			OwnerReplica: "replica-one",
		}},
		Registry:       registry,
		Forwarder:      &fakeReplicaForwarder{},
		ReplicaID:      "replica-one",
		DefaultTimeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = dispatcher.GRPC(t.Context(), key, &callhomev1.GrpcRequest{Method: "/example.Service/Get"})
	if !errors.Is(err, ErrCapabilityUnavailable) {
		t.Fatalf("GRPC() error = %v, want ErrCapabilityUnavailable", err)
	}
}

type fakeServerTunnelStream struct {
	ctx      context.Context
	received chan *callhomev1.TunnelMessage
	sent     chan *callhomev1.TunnelMessage
}

func newFakeServerTunnelStream(ctx context.Context) *fakeServerTunnelStream {
	return &fakeServerTunnelStream{
		ctx:      ctx,
		received: make(chan *callhomev1.TunnelMessage, 8),
		sent:     make(chan *callhomev1.TunnelMessage, 8),
	}
}

func (s *fakeServerTunnelStream) Send(message *callhomev1.TunnelMessage) error {
	// A real gRPC stream fails every Send once its context is done. Checking
	// first keeps that deterministic when the buffer still has room.
	if err := s.ctx.Err(); err != nil {
		return err
	}
	select {
	case s.sent <- message:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *fakeServerTunnelStream) Recv() (*callhomev1.TunnelMessage, error) {
	select {
	case message := <-s.received:
		return message, nil
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
}

func (s *fakeServerTunnelStream) SetHeader(metadata.MD) error  { return nil }
func (s *fakeServerTunnelStream) SendHeader(metadata.MD) error { return nil }
func (s *fakeServerTunnelStream) SetTrailer(metadata.MD)       {}
func (s *fakeServerTunnelStream) Context() context.Context     { return s.ctx }
func (s *fakeServerTunnelStream) SendMsg(any) error            { return nil }
func (s *fakeServerTunnelStream) RecvMsg(any) error            { return nil }
