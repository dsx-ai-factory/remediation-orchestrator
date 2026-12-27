// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nico

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	temporalworker "go.temporal.io/sdk/worker"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome"
	callhomev1 "github.com/dsx-ai-factory/remediation-orchestrator/sdk/agentrelay/callhome/v1"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

type recordingCallHomeDispatcher struct {
	restKey      callhome.SessionKey
	restRequest  *callhomev1.RestRequest
	restResult   *callhomev1.RestResponse
	restErr      error
	restDeadline time.Time
	restTimeout  time.Duration
	grpcKey      callhome.SessionKey
	grpcRequest  *callhomev1.GrpcRequest
	grpcResult   *callhomev1.GrpcResponse
	tunnelKey    callhome.SessionKey
	tunnelTarget string
	tunnelConn   net.Conn
	tunnelErr    error
}

func (d *recordingCallHomeDispatcher) REST(ctx context.Context, key callhome.SessionKey, request *callhomev1.RestRequest) (*callhomev1.RestResponse, error) {
	d.restKey = key
	d.restRequest = request
	d.restDeadline, _ = ctx.Deadline()
	d.restTimeout = time.Until(d.restDeadline)
	return d.restResult, d.restErr
}

func (d *recordingCallHomeDispatcher) GRPC(_ context.Context, key callhome.SessionKey, request *callhomev1.GrpcRequest) (*callhomev1.GrpcResponse, error) {
	d.grpcKey = key
	d.grpcRequest = request
	return d.grpcResult, nil
}

// OpenTunnel mirrors callhome.Dispatcher.OpenTunnel, which refuses a context
// without a deadline because that deadline bounds the tunnel's whole
// lifetime. Without the same check here, a caller that forgets the deadline
// passes its tests and fails only against the real dispatcher.
func (d *recordingCallHomeDispatcher) OpenTunnel(ctx context.Context, key callhome.SessionKey, target string) (net.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("Agent tunnel requires a finite session deadline")
	}
	d.tunnelKey = key
	d.tunnelTarget = target
	if d.tunnelErr != nil {
		return nil, d.tunnelErr
	}
	return d.tunnelConn, nil
}

func TestCallHomeRESTClientRoutesByTenantAndCluster(t *testing.T) {
	tenantUUID := uuid.New()
	dispatcher := &recordingCallHomeDispatcher{
		restResult: &callhomev1.RestResponse{StatusCode: http.StatusOK, BodyJson: []byte(`{"id":"machine-1"}`)},
	}
	client := &callHomeRESTClient{dispatcher: dispatcher, cluster: "hall-1", requestTimeout: 5 * time.Second}
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantUUID.String())
	var result struct {
		ID string `json:"id"`
	}
	err := client.doJSON(ctx, http.MethodGet, "v2/org/example/nico/machine/machine-1", url.Values{"siteId": {"site-1"}}, nil, &result, http.StatusOK)
	if err != nil {
		t.Fatalf("doJSON() error = %v", err)
	}
	if dispatcher.restKey != (callhome.SessionKey{TenantUUID: tenantUUID, SiteID: "hall-1"}) {
		t.Fatalf("REST key = %+v", dispatcher.restKey)
	}
	if dispatcher.restRequest.GetPath() != "v2/org/example/nico/machine/machine-1" {
		t.Fatalf("REST path = %q", dispatcher.restRequest.GetPath())
	}
	if result.ID != "machine-1" {
		t.Fatalf("response ID = %q", result.ID)
	}
}

func TestCallHomeRESTClientAppliesRequestTimeout(t *testing.T) {
	dispatcher := &recordingCallHomeDispatcher{
		restResult: &callhomev1.RestResponse{StatusCode: http.StatusOK},
	}
	client := &callHomeRESTClient{
		dispatcher:     dispatcher,
		cluster:        "hall-1",
		requestTimeout: 5 * time.Second,
	}
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.NewString())
	if err := client.doJSON(ctx, http.MethodGet, "status", nil, nil, nil, http.StatusOK); err != nil {
		t.Fatalf("doJSON() error = %v", err)
	}
	if dispatcher.restDeadline.IsZero() {
		t.Fatal("REST context has no deadline")
	}
	if timeout := dispatcher.restTimeout; timeout <= 0 || timeout > 5*time.Second {
		t.Fatalf("REST timeout = %s, want in (0s, 5s]", timeout)
	}
}

func TestCallHomeGRPCClientRoutesUnaryRequest(t *testing.T) {
	tenantUUID := uuid.New()
	payload, err := proto.Marshal(&emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher := &recordingCallHomeDispatcher{
		grpcResult: &callhomev1.GrpcResponse{Payload: payload},
	}
	client := &callHomeGRPCClient{dispatcher: dispatcher, cluster: "hall-1"}
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantUUID.String())
	if err := client.Invoke(ctx, "/example.Service/Get", &emptypb.Empty{}, &emptypb.Empty{}); err != nil {
		t.Fatalf("Invoke() error = %v", err)
	}
	if dispatcher.grpcKey != (callhome.SessionKey{TenantUUID: tenantUUID, SiteID: "hall-1"}) {
		t.Fatalf("gRPC key = %+v", dispatcher.grpcKey)
	}
	if dispatcher.grpcRequest.GetMethod() != "/example.Service/Get" {
		t.Fatalf("gRPC method = %q", dispatcher.grpcRequest.GetMethod())
	}
}

func TestCallHomeGRPCClientPreservesUpstreamStatus(t *testing.T) {
	dispatcher := &recordingCallHomeDispatcher{
		grpcResult: &callhomev1.GrpcResponse{StatusCode: int32(codes.NotFound), StatusMessage: "machine not found"},
	}
	client := &callHomeGRPCClient{dispatcher: dispatcher, cluster: "hall-1"}
	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.NewString())
	err := client.Invoke(ctx, "/example.Service/Get", &emptypb.Empty{}, &emptypb.Empty{})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("Invoke() code = %s, want %s", status.Code(err), codes.NotFound)
	}
}

func TestBmcResetRetriesWhileAgentReconnects(t *testing.T) {
	for _, reconnectErr := range []error{callhome.ErrSessionNotFound, callhome.ErrLocalSessionUnavailable} {
		t.Run(reconnectErr.Error(), func(t *testing.T) {
			dispatcher := &recordingCallHomeDispatcher{restErr: reconnectErr}
			acts := rackActivities(t, &client{
				cfg:      &resolvedRESTConfig{},
				callHome: &callHomeRESTClient{dispatcher: dispatcher, cluster: "dh1", requestTimeout: 5 * time.Second},
			})
			env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
			env.SetWorkerOptions(temporalworker.Options{
				BackgroundActivityContext: tenantcontext.WithTenantUUIDInContext(context.Background(), uuid.NewString()),
			})
			env.RegisterActivity(acts.BmcResetRESTActivity)
			_, err := env.ExecuteActivity(acts.BmcResetRESTActivity, BmcResetArgs{DataHall: "dh1", MachineID: "host-1"})
			if dispatcher.restRequest == nil {
				t.Fatal("BMC reset did not reach the Agent dispatcher")
			}
			var appErr *temporal.ApplicationError
			if err == nil || (errors.As(err, &appErr) && appErr.NonRetryable()) {
				t.Fatalf("BmcResetRESTActivity() error = %v, want retryable", err)
			}
		})
	}
}

func TestCallHomeRequiresTenantContext(t *testing.T) {
	dispatcher := &recordingCallHomeDispatcher{restResult: &callhomev1.RestResponse{StatusCode: http.StatusOK}}
	client := &callHomeRESTClient{dispatcher: dispatcher, cluster: "hall-1", requestTimeout: 5 * time.Second}
	err := client.doJSON(context.Background(), http.MethodGet, "status", nil, nil, nil, http.StatusOK)
	if err == nil {
		t.Fatal("doJSON() error = nil")
	}
}

func TestAgentCallHomeConfigDoesNotRequireIngressEndpoints(t *testing.T) {
	config := ModuleConfig{DataHalls: []DataHallConfig{{
		Cluster:       "data-hall-one",
		AgentCallHome: true,
	}}}
	if err := config.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestAgentCallHomeConfigRejectsAmbiguousIngressEndpoint(t *testing.T) {
	config := ModuleConfig{DataHalls: []DataHallConfig{{
		Cluster:       "data-hall-one",
		AgentCallHome: true,
		AgentRESTURL:  "https://agent.example.test",
	}}}
	if err := config.Validate(); err == nil {
		t.Fatal("Validate() error = nil")
	}
}

func TestNewModuleRoutesCallHomeTransportsByCluster(t *testing.T) {
	tenantUUID := uuid.New()
	payload, err := proto.Marshal(&emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	dispatcher := &recordingCallHomeDispatcher{
		restResult: &callhomev1.RestResponse{StatusCode: http.StatusOK, BodyJson: []byte(`{"id":"m1"}`)},
		grpcResult: &callhomev1.GrpcResponse{Payload: payload},
	}
	cfg := ModuleConfig{DataHalls: []DataHallConfig{{
		Cluster:       "hall-two",
		AgentCallHome: true,
	}}}
	mod, err := NewModule(&cfg, workertest.NewRecordingWorker(), WithCallHomeDispatcher(dispatcher))
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	t.Cleanup(func() { _ = mod.Close() })

	ctx := tenantcontext.WithTenantUUIDInContext(context.Background(), tenantUUID.String())
	wantKey := callhome.SessionKey{TenantUUID: tenantUUID, SiteID: "hall-two"}

	if _, getErr := mod.activities.halls[0].client.GetMachine(ctx, "m1"); getErr != nil {
		t.Fatalf("REST GetMachine() error = %v", getErr)
	}
	if dispatcher.restKey != wantKey {
		t.Fatalf("REST key = %+v, want %+v", dispatcher.restKey, wantKey)
	}
	if invokeErr := mod.activities.halls[0].admin.Invoke(ctx, "/example.Service/Get", &emptypb.Empty{}, &emptypb.Empty{}); invokeErr != nil {
		t.Fatalf("gRPC Invoke() error = %v", invokeErr)
	}
	if dispatcher.grpcKey != wantKey {
		t.Fatalf("gRPC key = %+v, want %+v", dispatcher.grpcKey, wantKey)
	}
}
