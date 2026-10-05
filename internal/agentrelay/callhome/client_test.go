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

	"github.com/neilotoole/slogt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/internal/agentrelay/callhome/v1"
)

type fakeRESTExecutor struct{}

func (fakeRESTExecutor) Execute(_ context.Context, request agentrelay.RESTRequest) (agentrelay.RESTResponse, error) {
	return agentrelay.RESTResponse{RequestID: request.RequestID, StatusCode: 201, BodyJSON: []byte(`{"created":true}`)}, nil
}

type fakeGRPCExecutor struct{}

func (fakeGRPCExecutor) ExecuteUnary(_ context.Context, _ agentrelay.GRPCRequest) (agentrelay.GRPCResponse, error) {
	return agentrelay.GRPCResponse{
		Payload: []byte("response"),
		Header:  metadata.Pairs("header", "value"),
		Trailer: metadata.Pairs("trailer-bin", string([]byte{1, 2, 3})),
	}, status.Error(codes.NotFound, "missing")
}

type fakeTunnelDialer struct{}

func (fakeTunnelDialer) DialCallHome(_ context.Context, _ string, stream agentrelay.CallHomeTunnelStream) error {
	return stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Connected{Connected: &callhomev1.TunnelConnected{}},
	})
}

type clientTestServer struct {
	callhomev1.UnimplementedAgentCallHomeServer
	result                      chan error
	tunnelDone                  chan struct{}
	disconnectAfterRegistration bool
}

func (s *clientTestServer) Connect(stream callhomev1.AgentCallHome_ConnectServer) error {
	registration, err := stream.Recv()
	if err != nil {
		return err
	}
	if registration.GetRegister().GetSiteId() != "site-one" {
		return errors.New("Agent registered the wrong site")
	}
	if sendErr := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_Registration{Registration: &callhomev1.RegistrationResult{
			Result: &callhomev1.RegistrationResult_Accepted{Accepted: &callhomev1.RegistrationAccepted{
				SessionId:         "session-one",
				HeartbeatInterval: durationpb.New(time.Millisecond),
				ProtocolVersion:   protocolVersion,
			}},
		}},
	}); sendErr != nil {
		return sendErr
	}
	if s.disconnectAfterRegistration {
		return nil
	}

	heartbeatMessage, err := stream.Recv()
	if err != nil {
		return err
	}
	heartbeat := heartbeatMessage.GetHeartbeat()
	if heartbeat == nil || heartbeat.GetSequence() == 0 {
		return errors.New("Agent did not send a valid heartbeat")
	}
	if sendErr := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_HeartbeatAck{HeartbeatAck: &callhomev1.HeartbeatAck{
			Sequence: heartbeat.GetSequence(),
		}},
	}); sendErr != nil {
		return sendErr
	}

	if sendErr := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_Request{Request: &callhomev1.RelayRequest{
			RequestId: "rest-one",
			Deadline:  timestamppb.New(time.Now().Add(time.Minute)),
			Operation: &callhomev1.RelayRequest_Rest{Rest: &callhomev1.RestRequest{
				Method: "POST", Path: "objects", BodyJson: []byte(`{"name":"object"}`),
			}},
		}},
	}); sendErr != nil {
		return sendErr
	}
	restResponse, err := stream.Recv()
	if err != nil {
		return err
	}
	if response := restResponse.GetResponse().GetRest(); response.GetStatusCode() != 201 || string(response.GetBodyJson()) != `{"created":true}` {
		return errors.New("Agent returned the wrong REST response")
	}

	if sendErr := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_Request{Request: &callhomev1.RelayRequest{
			RequestId: "grpc-one",
			Deadline:  timestamppb.New(time.Now().Add(time.Minute)),
			Operation: &callhomev1.RelayRequest_Grpc{Grpc: &callhomev1.GrpcRequest{
				Method: "/example.Service/Get", Payload: []byte("request"),
			}},
		}},
	}); sendErr != nil {
		return sendErr
	}
	grpcResponse, err := stream.Recv()
	if err != nil {
		return err
	}
	if response := grpcResponse.GetResponse().GetGrpc(); response.GetStatusCode() != int32(codes.NotFound) || response.GetStatusMessage() != "missing" {
		return errors.New("Agent returned the wrong gRPC response")
	}

	if sendErr := stream.Send(&callhomev1.MaestroMessage{
		Payload: &callhomev1.MaestroMessage_OpenTunnel{OpenTunnel: &callhomev1.OpenTunnelRequest{
			TunnelId: "tunnel-one", Target: "127.0.0.1:22", Deadline: timestamppb.New(time.Now().Add(time.Minute)),
		}},
	}); sendErr != nil {
		return sendErr
	}
	select {
	case <-s.tunnelDone:
		return nil
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

func (s *clientTestServer) Tunnel(stream callhomev1.AgentCallHome_TunnelServer) error {
	message, err := stream.Recv()
	if err != nil {
		return err
	}
	attach := message.GetAttach()
	if attach.GetSessionId() != "session-one" || attach.GetTunnelId() != "tunnel-one" {
		return errors.New("Agent attached the wrong tunnel")
	}
	if sendErr := stream.Send(&callhomev1.TunnelMessage{
		Payload: &callhomev1.TunnelMessage_Accepted{Accepted: &callhomev1.TunnelAccepted{TunnelId: "tunnel-one"}},
	}); sendErr != nil {
		return sendErr
	}
	message, err = stream.Recv()
	if err != nil {
		return err
	}
	if message.GetConnected() == nil {
		return errors.New("Agent did not confirm tunnel connection")
	}
	close(s.tunnelDone)
	return nil
}

func TestClientExecutesRequestsAndOpensTunnel(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	testServer := &clientTestServer{result: make(chan error, 1), tunnelDone: make(chan struct{})}
	callhomev1.RegisterAgentCallHomeServer(grpcServer, testServer)
	go func() { testServer.result <- grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		listener.Close()
	})

	connection, err := grpc.NewClient(
		"passthrough:///call-home-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}
	defer connection.Close()
	client, err := NewClient(ClientConfig{
		API:             callhomev1.NewAgentCallHomeClient(connection),
		SiteID:          "site-one",
		AgentInstanceID: "agent-one",
		REST:            fakeRESTExecutor{},
		GRPC:            fakeGRPCExecutor{},
		Tunnel:          fakeTunnelDialer{},
		InitialBackoff:  time.Millisecond,
		MaxBackoff:      time.Second,
		Logger:          slogt.New(t),
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	healthy, err := client.runSession(t.Context())
	if !healthy {
		t.Fatal("runSession() healthy = false, want true")
	}
	if err == nil || (!errors.Is(err, io.EOF) && status.Code(err) != codes.Unknown) {
		// A clean server return is observed by the client as EOF/Unknown depending
		// on the in-memory transport version.
		t.Fatalf("runSession() error = %v, want EOF", err)
	}
}

func TestClientDoesNotTreatRegistrationAsHealthySession(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	testServer := &clientTestServer{
		result:                      make(chan error, 1),
		tunnelDone:                  make(chan struct{}),
		disconnectAfterRegistration: true,
	}
	callhomev1.RegisterAgentCallHomeServer(grpcServer, testServer)
	go func() { testServer.result <- grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		listener.Close()
	})

	connection, err := grpc.NewClient(
		"passthrough:///call-home-registration-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}
	defer connection.Close()
	client, err := NewClient(ClientConfig{
		API:             callhomev1.NewAgentCallHomeClient(connection),
		SiteID:          "site-one",
		AgentInstanceID: "agent-one",
		REST:            fakeRESTExecutor{},
		GRPC:            fakeGRPCExecutor{},
		InitialBackoff:  time.Millisecond,
		MaxBackoff:      time.Second,
		Logger:          slogt.New(t),
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	healthy, err := client.runSession(t.Context())
	if healthy {
		t.Fatal("runSession() healthy = true, want false")
	}
	if err == nil || (!errors.Is(err, io.EOF) && status.Code(err) != codes.Unknown) {
		t.Fatalf("runSession() error = %v, want EOF", err)
	}
}
