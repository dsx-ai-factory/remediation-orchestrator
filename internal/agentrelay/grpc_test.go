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
	"net"
	"testing"

	nicopb "github.com/NVIDIA/infra-controller/rest-api/proto/core/gen/v1"
	"github.com/neilotoole/slogt"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

type forgeTestServer struct {
	nicopb.UnimplementedForgeServer
	metadata chan metadata.MD
	streams  chan struct{}
}

func (s *forgeTestServer) Echo(ctx context.Context, request *nicopb.EchoRequest) (*nicopb.EchoResponse, error) {
	incoming, _ := metadata.FromIncomingContext(ctx)
	if s.metadata != nil {
		s.metadata <- incoming
	}
	if request.Message == "deny" {
		return nil, status.Error(codes.PermissionDenied, "denied by nico")
	}
	if err := grpc.SetHeader(ctx, metadata.Pairs("nico-header", "present")); err != nil {
		return nil, err
	}
	grpc.SetTrailer(ctx, metadata.Pairs("nico-trailer", "present"))
	return &nicopb.EchoResponse{Message: request.Message}, nil
}

func (s *forgeTestServer) ScoutStream(stream grpc.BidiStreamingServer[nicopb.ScoutStreamApiBoundMessage, nicopb.ScoutStreamScoutBoundMessage]) error {
	if s.streams != nil {
		s.streams <- struct{}{}
	}
	return nil
}

func TestRelayForwardsForgeRPC(t *testing.T) {
	upstreamServer := &forgeTestServer{metadata: make(chan metadata.MD, 1)}
	upstreamConnection := startForgeServer(t, upstreamServer)
	relay := newTestGRPCRelay(t, upstreamConnection, newTestMetrics(t))
	proxyConnection := startRelayServer(t, relay)
	client := nicopb.NewForgeClient(proxyConnection)

	ctx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
		"x-request-id", "request-123",
		"authorization", "must-not-be-forwarded",
		"x-arbitrary", "must-not-be-forwarded",
	))
	var header metadata.MD
	var trailer metadata.MD
	response, err := client.Echo(ctx, &nicopb.EchoRequest{Message: "hello"}, grpc.Header(&header), grpc.Trailer(&trailer))
	if err != nil {
		t.Fatalf("Echo() error = %v", err)
	}
	if response.Message != "hello" {
		t.Fatalf("Echo() message = %q, want hello", response.Message)
	}
	if got := header.Get("nico-header"); len(got) != 1 || got[0] != "present" {
		t.Fatalf("header = %v, want nico-header=present", header)
	}
	if got := trailer.Get("nico-trailer"); len(got) != 1 || got[0] != "present" {
		t.Fatalf("trailer = %v, want nico-trailer=present", trailer)
	}

	forwarded := <-upstreamServer.metadata
	if got := forwarded.Get("x-request-id"); len(got) != 1 || got[0] != "request-123" {
		t.Fatalf("forwarded request ID = %v, want request-123", got)
	}
	if got := forwarded.Get("authorization"); len(got) != 0 {
		t.Fatalf("forwarded authorization = %v, want none", got)
	}
	if got := forwarded.Get("x-arbitrary"); len(got) != 0 {
		t.Fatalf("forwarded arbitrary metadata = %v, want none", got)
	}
}

func TestGRPCRelayRecordsRequestMetrics(t *testing.T) {
	upstreamConnection := startForgeServer(t, &forgeTestServer{})
	metrics, reader := newCollectingTestMetrics(t)
	relay := newTestGRPCRelay(t, upstreamConnection, metrics)
	client := nicopb.NewForgeClient(startRelayServer(t, relay))

	if _, err := client.Echo(context.Background(), &nicopb.EchoRequest{Message: "hello"}); err != nil {
		t.Fatalf("Echo() error = %v", err)
	}
	assertRequestMetrics(t, reader, protocolGRPC, "/forge.Forge/Echo", codes.OK.String())
}

func TestRelayPreservesUpstreamStatus(t *testing.T) {
	upstreamServer := &forgeTestServer{metadata: make(chan metadata.MD, 1)}
	upstreamConnection := startForgeServer(t, upstreamServer)
	relay := newTestGRPCRelay(t, upstreamConnection, newTestMetrics(t))
	client := nicopb.NewForgeClient(startRelayServer(t, relay))

	_, err := client.Echo(context.Background(), &nicopb.EchoRequest{Message: "deny"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Echo() code = %v, want PermissionDenied; error = %v", status.Code(err), err)
	}
}

func TestRelayDoesNotForwardBidirectionalStream(t *testing.T) {
	streamCalls := make(chan struct{}, 1)
	upstreamConnection := startForgeServer(t, &forgeTestServer{streams: streamCalls})
	relay := newTestGRPCRelay(t, upstreamConnection, newTestMetrics(t))
	client := nicopb.NewForgeClient(startRelayServer(t, relay))

	stream, err := client.ScoutStream(context.Background())
	if err != nil {
		t.Fatalf("ScoutStream() error = %v", err)
	}
	_ = stream.Send(&nicopb.ScoutStreamApiBoundMessage{})
	if _, err = stream.Recv(); status.Code(err) != codes.Unimplemented {
		t.Fatalf("ScoutStream.Recv() code = %v, want Unimplemented; error = %v", status.Code(err), err)
	}
	select {
	case <-streamCalls:
		t.Fatal("ScoutStream reached upstream NICo")
	default:
	}
}

func TestRelayRejectsNonForgeService(t *testing.T) {
	upstreamServer := &forgeTestServer{metadata: make(chan metadata.MD, 1)}
	upstreamConnection := startForgeServer(t, upstreamServer)
	relay := newTestGRPCRelay(t, upstreamConnection, newTestMetrics(t))
	connection := startRelayServer(t, relay)

	err := connection.Invoke(context.Background(), "/grpc.health.v1.Health/Check", &emptypb.Empty{}, &emptypb.Empty{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("Invoke() code = %v, want Unimplemented; error = %v", status.Code(err), err)
	}
}

func TestNewGRPCExecutorRequiresUpstream(t *testing.T) {
	if _, err := NewGRPCExecutor(nil, newTestMetrics(t)); err == nil {
		t.Fatal("NewGRPCExecutor(nil) succeeded, want error")
	}
}

func TestGRPCExecutorCanBeCalledWithoutInboundServer(t *testing.T) {
	upstreamServer := &forgeTestServer{metadata: make(chan metadata.MD, 1)}
	upstreamConnection := startForgeServer(t, upstreamServer)
	executor, err := NewGRPCExecutor(upstreamConnection, newTestMetrics(t))
	if err != nil {
		t.Fatalf("NewGRPCExecutor() error = %v", err)
	}
	requestPayload, err := proto.Marshal(&nicopb.EchoRequest{Message: "direct"})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}

	response, err := executor.ExecuteUnary(context.Background(), GRPCRequest{
		Method:    "/forge.Forge/Echo",
		RequestID: "direct-request",
		Payload:   requestPayload,
	})
	if err != nil {
		t.Fatalf("ExecuteUnary() error = %v", err)
	}
	var decoded nicopb.EchoResponse
	if err := proto.Unmarshal(response.Payload, &decoded); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if decoded.Message != "direct" {
		t.Fatalf("response message = %q, want direct", decoded.Message)
	}
	forwarded := <-upstreamServer.metadata
	if got := forwarded.Get("x-request-id"); len(got) != 1 || got[0] != "direct-request" {
		t.Fatalf("forwarded request ID = %v, want direct-request", got)
	}
}

func TestDialNICoGRPCRequiresCompleteConfig(t *testing.T) {
	if _, err := DialNICoGRPC(NICoGRPCConfig{}); err == nil {
		t.Fatal("DialNICoGRPC(empty config) succeeded, want error")
	}
}

func startForgeServer(t *testing.T, service nicopb.ForgeServer) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	nicopb.RegisterForgeServer(server, service)
	go func() {
		if err := server.Serve(listener); err != nil {
			t.Errorf("upstream Serve() error = %v", err)
		}
	}()
	t.Cleanup(server.Stop)
	return dialBuffer(t, listener)
}

func startRelayServer(t *testing.T, relay *GRPCRelay) *grpc.ClientConn {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(relay.ServerOptions()...)
	go func() {
		if err := server.Serve(listener); err != nil {
			t.Errorf("relay Serve() error = %v", err)
		}
	}()
	t.Cleanup(server.Stop)
	return dialBuffer(t, listener)
}

func newTestGRPCRelay(t *testing.T, upstream *grpc.ClientConn, metrics *Metrics) *GRPCRelay {
	t.Helper()
	executor, err := NewGRPCExecutor(upstream, metrics)
	if err != nil {
		t.Fatalf("NewGRPCExecutor() error = %v", err)
	}
	relay, err := NewGRPCRelay(executor, slogt.New(t), metrics)
	if err != nil {
		t.Fatalf("NewGRPCRelay() error = %v", err)
	}
	return relay
}

func dialBuffer(t *testing.T, listener *bufconn.Listener) *grpc.ClientConn {
	t.Helper()
	connection, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
	)
	if err != nil {
		t.Fatalf("grpc.NewClient() error = %v", err)
	}
	t.Cleanup(func() { connection.Close() })
	return connection
}
