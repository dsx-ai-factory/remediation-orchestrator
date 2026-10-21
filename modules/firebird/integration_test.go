// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package firebird

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type firebirdTLSSimulator struct {
	v1.UnimplementedUserManagementServiceServer
	v1.UnimplementedProjectServiceServer
	v1.UnimplementedBMServiceServer
	v1.UnimplementedOperationServiceServer
	v1.UnimplementedMaintenanceEventServiceServer

	mu                    sync.Mutex
	tokenHadAuthorization bool
	tokenCalls            int
	activeToken           string
	expireFirstToken      bool
	projectCalls          int
	operationPolls        int
	totalOperationPolls   int
	powerState            v1.BMPowerStatus_PowerState
	lastAction            v1.OperationAction
}

func (s *firebirdTLSSimulator) Token(ctx context.Context, request *v1.TokenRequest) (*v1.TokenResponse, error) {
	incoming, _ := metadata.FromIncomingContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenHadAuthorization = len(incoming.Get("authorization")) > 0
	if request.GetGrantType() != "client_credentials" || request.GetClientId() != "client" || request.GetClientSecret() != "secret" {
		return nil, status.Error(codes.Unauthenticated, "invalid credentials")
	}
	s.tokenCalls++
	s.activeToken = fmt.Sprintf("access-%d", s.tokenCalls)
	return &v1.TokenResponse{AccessToken: s.activeToken, RefreshToken: fmt.Sprintf("refresh-%d", s.tokenCalls), ExpiresIn: 3600}, nil
}

func (s *firebirdTLSSimulator) ListProjects(ctx context.Context, request *v1.ListProjectsRequest) (*v1.ListProjectsResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.projectCalls++
	if s.projectCalls == 1 {
		return nil, status.Error(codes.Unavailable, "transient project-list failure")
	}
	switch request.GetPageToken() {
	case "":
		s.expireFirstToken = true
		return &v1.ListProjectsResponse{
			Projects:      []*v1.Project{{Id: "project.other", Name: "other"}},
			NextPageToken: "projects-2",
		}, nil
	case "projects-2":
		return &v1.ListProjectsResponse{Projects: []*v1.Project{
			{Id: "project.default", Name: "default"},
			{Id: "project.alternate", Name: "alternate"},
		}}, nil
	default:
		return nil, status.Error(codes.InvalidArgument, "unexpected project page token")
	}
}

func (s *firebirdTLSSimulator) ListBMs(ctx context.Context, request *v1.ListBMsRequest) (*v1.ListBMsResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	switch request.GetProjectId() {
	case "project.default":
		if request.GetPageToken() == "" {
			return &v1.ListBMsResponse{
				Items:         []*v1.BM{{Id: "bm.other", ProjectId: "project.default", Name: "other"}},
				NextPageToken: "bms-2",
			}, nil
		}
		if request.GetPageToken() == "bms-2" {
			return &v1.ListBMsResponse{Items: []*v1.BM{{
				Id: "bm.1", ProjectId: "project.default", Name: "node-1", PowerState: v1.BMPowerStatus_ON,
			}}}, nil
		}
	case "project.alternate":
		return &v1.ListBMsResponse{Items: []*v1.BM{{
			Id: "bm.alt", ProjectId: "project.alternate", Name: "node-alt", PowerState: v1.BMPowerStatus_OFF,
		}}}, nil
	}
	return nil, status.Error(codes.NotFound, "project or page")
}

func (s *firebirdTLSSimulator) ListTenantBMs(ctx context.Context, request *v1.ListTenantBMsRequest) (*v1.ListBMsResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	if request.GetPageToken() == "" {
		return &v1.ListBMsResponse{
			Items:         []*v1.BM{{Id: "bm.1", ProjectId: "project.default", Name: "node-1", PowerState: v1.BMPowerStatus_ON}},
			NextPageToken: "tenant-bms-2",
		}, nil
	}
	return &v1.ListBMsResponse{Items: []*v1.BM{{
		Id: "bm.alt", ProjectId: "project.alternate", Name: "node-alt", PowerState: v1.BMPowerStatus_OFF,
	}}}, nil
}

func (s *firebirdTLSSimulator) GetBM(ctx context.Context, request *v1.GetBMRequest) (*v1.BMResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &v1.BMResponse{Bm: &v1.BM{
		Id: request.GetBmId(), ProjectId: request.GetProjectId(), Name: "node-1", PowerState: s.powerState,
	}}, nil
}

func (s *firebirdTLSSimulator) PowerOnBM(ctx context.Context, _ *v1.PowerControlBMRequest) (*v1.OperationResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.powerState = v1.BMPowerStatus_ON
	s.lastAction = v1.OperationAction_POWER_ON
	s.operationPolls = 0
	s.mu.Unlock()
	return operationResponse(v1.OperationAction_POWER_ON, v1.OperationStatus_IN_PROGRESS), nil
}

func (s *firebirdTLSSimulator) PowerOffBM(ctx context.Context, _ *v1.PowerControlBMRequest) (*v1.OperationResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.powerState = v1.BMPowerStatus_OFF
	s.lastAction = v1.OperationAction_POWER_OFF
	s.operationPolls = 0
	s.mu.Unlock()
	return operationResponse(v1.OperationAction_POWER_OFF, v1.OperationStatus_IN_PROGRESS), nil
}

func (s *firebirdTLSSimulator) RebootBM(ctx context.Context, _ *v1.PowerControlBMRequest) (*v1.OperationResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.lastAction = v1.OperationAction_REBOOT
	s.operationPolls = 0
	s.mu.Unlock()
	return operationResponse(v1.OperationAction_REBOOT, v1.OperationStatus_IN_PROGRESS), nil
}

func (s *firebirdTLSSimulator) GetOperation(ctx context.Context, _ *v1.GetOperationRequest) (*v1.OperationResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.operationPolls++
	s.totalOperationPolls++
	if s.operationPolls == 1 {
		return nil, status.Error(codes.Unavailable, "transient operation failure")
	}
	operationStatus := v1.OperationStatus_IN_PROGRESS
	if s.operationPolls >= 3 {
		operationStatus = v1.OperationStatus_COMPLETED
	}
	return operationResponse(s.lastAction, operationStatus), nil
}

func (s *firebirdTLSSimulator) ListMaintenanceEvents(ctx context.Context, request *v1.ListMaintenanceEventsRequest) (*v1.ListMaintenanceEventsResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	if request.GetPageToken() == "" {
		ticketURL := "https://example.test/share/tickets/test-token"
		return &v1.ListMaintenanceEventsResponse{
			Items: []*v1.MaintenanceEvent{{
				Id: "maintenance.1", BmId: "bm.1", Status: v1.MaintenanceEventStatusEnum_ACTIVE,
				Severity: v1.MaintenanceEventSeverityEnum_S1_HIGH, TicketUrl: &ticketURL,
			}},
			NextPageToken: "maintenance-2",
		}, nil
	}
	return &v1.ListMaintenanceEventsResponse{Items: []*v1.MaintenanceEvent{{
		Id: "maintenance.2", BmId: "bm.alt", Status: v1.MaintenanceEventStatusEnum_ACTIVE,
		Severity: v1.MaintenanceEventSeverityEnum_S2_MEDIUM,
	}}}, nil
}

func (s *firebirdTLSSimulator) GetMaintenanceEvent(ctx context.Context, request *v1.GetMaintenanceEventRequest) (*v1.GetMaintenanceEventResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	return &v1.GetMaintenanceEventResponse{Event: &v1.MaintenanceEvent{
		Id: request.GetEventId(), BmId: "bm.1", Status: v1.MaintenanceEventStatusEnum_ACTIVE,
	}}, nil
}

func (s *firebirdTLSSimulator) CreateMaintenanceEventForInstance(ctx context.Context, request *v1.CreateMaintenanceEventForInstanceRequest) (*v1.MaintenanceEventResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	return &v1.MaintenanceEventResponse{Event: &v1.MaintenanceEvent{
		Id: "maintenance.created", BmId: request.GetBmId(), Status: v1.MaintenanceEventStatusEnum_ACTIVE,
		Severity: request.GetSeverity(), Code: request.Code, Comment: request.Comment,
	}}, nil
}

func (s *firebirdTLSSimulator) AckMaintenanceEvent(ctx context.Context, request *v1.AckMaintenanceEventRequest) (*v1.MaintenanceEventResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	return &v1.MaintenanceEventResponse{Event: &v1.MaintenanceEvent{
		Id: request.GetEventId(), BmId: "bm.1", Status: v1.MaintenanceEventStatusEnum_ACTIVE,
		AckStatus: v1.MaintenanceEventAckStatusEnum_ACKED,
	}}, nil
}

func (s *firebirdTLSSimulator) AckMaintenanceEventsForInstance(ctx context.Context, request *v1.AckMaintenanceEventsForInstanceRequest) (*v1.MaintenanceEventResponse, error) {
	if err := s.requireAuth(ctx); err != nil {
		return nil, err
	}
	return &v1.MaintenanceEventResponse{Event: &v1.MaintenanceEvent{
		Id: "maintenance.1", BmId: request.GetBmId(), Status: v1.MaintenanceEventStatusEnum_ACTIVE,
		AckStatus: v1.MaintenanceEventAckStatusEnum_ACKED,
	}}, nil
}

func (s *firebirdTLSSimulator) requireAuth(ctx context.Context) error {
	incoming, _ := metadata.FromIncomingContext(ctx)
	values := incoming.Get("authorization")
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(values) != 1 ||
		values[0] != "Bearer "+s.activeToken ||
		(s.expireFirstToken && values[0] == "Bearer access-1") {
		return status.Error(codes.Unauthenticated, "missing token")
	}
	return nil
}

func operationResponse(action v1.OperationAction, operationStatus v1.OperationStatus) *v1.OperationResponse {
	return &v1.OperationResponse{Operation: &v1.Operation{
		Id: "operation.1", Action: action, Status: operationStatus, ResourceId: "bm.1",
	}}
}

func TestTLSClientExercisesDiscoveryPowerOperationsAndMaintenance(t *testing.T) {
	t.Parallel()
	serverTLS, roots := testTLSConfig(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	simulator := &firebirdTLSSimulator{powerState: v1.BMPowerStatus_ON}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	v1.RegisterUserManagementServiceServer(server, simulator)
	v1.RegisterProjectServiceServer(server, simulator)
	v1.RegisterBMServiceServer(server, simulator)
	v1.RegisterOperationServiceServer(server, simulator)
	v1.RegisterMaintenanceEventServiceServer(server, simulator)
	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	config := ModuleConfig{
		GRPCEndpoint: fmt.Sprintf("https:%s%s", "//", listener.Addr()),
		ClientID:     "client",
		ClientSecret: "secret",
	}.WithDefaults()
	client, err := newClient(config, &clientOptions{tlsConfig: &tls.Config{
		RootCAs:    roots,
		MinVersion: tls.VersionTLS12,
	}, sleep: func(context.Context, time.Duration) error { return nil }, random: func() float64 { return 0.5 }})
	if err != nil {
		t.Fatalf("newClient() error = %v", err)
	}
	t.Cleanup(func() { _ = client.close() })

	a := newActivities(&staticClientAcquirer{client: client})
	a.sleep = func(context.Context, time.Duration) error { return nil }
	a.heartbeat = func(context.Context, ...any) {}
	result, err := a.listBMs(context.Background(), config, projectArgs{})
	if err != nil {
		t.Fatalf("listBMs() error = %v", err)
	}
	if len(result.BMs) != 2 || result.BMs[1].ID != "bm.1" {
		t.Fatalf("BMs = %+v", result.BMs)
	}
	tenantBMs, err := a.listTenantBMs(context.Background(), config, struct{}{})
	if err != nil || len(tenantBMs.BMs) != 2 {
		t.Fatalf("listTenantBMs() = %+v, %v", tenantBMs, err)
	}

	override, err := a.listBMs(context.Background(), config, projectArgs{Project: "alternate"})
	if err != nil || len(override.BMs) != 1 || override.BMs[0].ProjectID != "project.alternate" {
		t.Fatalf("alternate project BMs = %+v, %v", override, err)
	}

	power, err := a.powerBM(context.Background(), config, powerBMArgs{BM: "node-1", Action: "power_off"})
	if err != nil || power.Operation.Status != "IN_PROGRESS" {
		t.Fatalf("powerBM() = %+v, %v", power, err)
	}
	completed, err := a.waitOperation(context.Background(), config, waitOperationArgs{OperationID: power.Operation.ID})
	if err != nil || completed.Operation.Status != "COMPLETED" {
		t.Fatalf("waitOperation() = %+v, %v", completed, err)
	}
	power, err = a.powerBM(context.Background(), config, powerBMArgs{BM: "node-1", Action: "power_on"})
	if err != nil || power.Operation.Action != "POWER_ON" {
		t.Fatalf("power_on powerBM() = %+v, %v", power, err)
	}
	power, err = a.powerBM(context.Background(), config, powerBMArgs{BM: "node-1", Action: "reboot"})
	if err != nil || power.Operation.Action != "REBOOT" {
		t.Fatalf("reboot powerBM() = %+v, %v", power, err)
	}

	events, err := a.listMaintenanceEvents(context.Background(), config, listMaintenanceEventsArgs{Status: "active"})
	if err != nil || len(events.Events) != 2 || events.Events[0].TicketURL == "" {
		t.Fatalf("listMaintenanceEvents() = %+v, %v", events, err)
	}
	fetched, err := a.getMaintenanceEvent(context.Background(), config, maintenanceEventArgs{EventID: "maintenance.1"})
	if err != nil || fetched.Event.ID != "maintenance.1" {
		t.Fatalf("getMaintenanceEvent() = %+v, %v", fetched, err)
	}
	created, err := a.createMaintenanceEvent(context.Background(), config, createMaintenanceEventArgs{
		BM: "node-1", Severity: "S1_HIGH", Code: "test-code", Comment: "test comment",
	})
	if err != nil || created.Event.ID != "maintenance.created" || created.Event.Severity != "S1_HIGH" {
		t.Fatalf("createMaintenanceEvent() = %+v, %v", created, err)
	}
	acked, err := a.ackMaintenanceEvent(context.Background(), config, maintenanceEventArgs{EventID: "maintenance.1"})
	if err != nil || acked.Event.AckStatus != "ACKED" {
		t.Fatalf("ackMaintenanceEvent() = %+v, %v", acked, err)
	}
	acked, err = a.ackMaintenanceEventsForBM(context.Background(), config, getBMArgs{BM: "node-1"})
	if err != nil || acked.Event.BMID != "bm.1" || acked.Event.AckStatus != "ACKED" {
		t.Fatalf("ackMaintenanceEventsForBM() = %+v, %v", acked, err)
	}

	simulator.mu.Lock()
	defer simulator.mu.Unlock()
	if simulator.tokenHadAuthorization {
		t.Fatal("token request included authorization metadata")
	}
	if simulator.tokenCalls != 2 {
		t.Fatalf("token calls = %d, want 2 after simulated token expiry", simulator.tokenCalls)
	}
	if simulator.projectCalls < 3 {
		t.Fatalf("project calls = %d, want transient retry and pagination", simulator.projectCalls)
	}
	if simulator.totalOperationPolls != 3 {
		t.Fatalf("operation polls = %d, want transient retry plus asynchronous completion", simulator.totalOperationPolls)
	}
}

func testTLSConfig(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "Firebird test simulator"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:         true,
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("failed to add simulator root CA")
	}
	return &tls.Config{
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
	}, roots
}
