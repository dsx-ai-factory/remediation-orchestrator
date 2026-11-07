// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"cloud.google.com/go/logging/apiv2/loggingpb"
	"cloud.google.com/go/logging/logadmin"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type repairEventLoggingServer struct {
	loggingpb.UnimplementedLoggingServiceV2Server
	t        *testing.T
	wantZone string
	response *loggingpb.ListLogEntriesResponse
	err      error
	called   atomic.Bool
}

func (s *repairEventLoggingServer) ListLogEntries(_ context.Context, req *loggingpb.ListLogEntriesRequest) (*loggingpb.ListLogEntriesResponse, error) {
	s.called.Store(true)
	if !slices.Equal(req.GetResourceNames(), []string{"projects/" + testProject}) {
		s.t.Errorf("resource names = %q, want projects/%s", req.GetResourceNames(), testProject)
	}
	wantFilter := `logName="projects/test-project/logs/cloudaudit.googleapis.com%2Fsystem_event" AND resource.type="gce_instance" AND protoPayload.resourceName="projects/test-project/zones/` + s.wantZone + `/instances/test-instance" AND (protoPayload.methodName="` + repairEventMethodNames[0] + `") AND timestamp>="2026-11-06T12:00:00Z"`
	if req.GetFilter() != wantFilter {
		s.t.Errorf("filter = %q, want %q", req.GetFilter(), wantFilter)
	}
	if req.GetOrderBy() != "timestamp desc" {
		s.t.Errorf("order = %q, want timestamp desc", req.GetOrderBy())
	}
	return s.response, s.err
}

func TestCheckRepairEvent(t *testing.T) {
	for _, tc := range []struct {
		name          string
		zone          string
		entry         bool
		apiErr        error
		missingClient bool
		wantErr       string
	}{
		{name: "repair found with configured zone", entry: true},
		{name: "repair found with explicit zone", zone: "repair-zone", entry: true},
		{name: "no repair yet", wantErr: "no repair event found for instance test-instance since 2026-11-06T12:00:00Z"},
		{name: "logging API failure", apiErr: status.Error(codes.PermissionDenied, "logs access denied"), wantErr: "failed to read repair events for instance test-instance"},
		{name: "logging unavailable", missingClient: true, wantErr: "logging client is not configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clients := &gcpClients{}
			zone := tc.zone
			if zone == "" {
				zone = testZone
			}
			service := &repairEventLoggingServer{t: t, wantZone: zone, response: &loggingpb.ListLogEntriesResponse{}, err: tc.apiErr}
			if tc.entry {
				service.response.Entries = []*loggingpb.LogEntry{{Timestamp: timestamppb.New(time.Date(2026, 11, 6, 12, 1, 0, 0, time.UTC))}}
			}
			if !tc.missingClient {
				server := grpc.NewServer()
				loggingpb.RegisterLoggingServiceV2Server(server, service)
				t.Cleanup(server.Stop)
				testServer := httptest.NewUnstartedServer(server)
				testServer.EnableHTTP2 = true
				testServer.StartTLS()
				t.Cleanup(testServer.Close)
				roots := x509.NewCertPool()
				roots.AddCert(testServer.Certificate())
				client, err := logadmin.NewClient(t.Context(), testProject,
					option.WithEndpoint(testServer.Listener.Addr().String()),
					option.WithoutAuthentication(),
					option.WithGRPCDialOption(grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: roots}))),
				)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = client.Close() })
				clients.loggingClient = client
			}
			ga := &gcpActivities{
				clientProvider: &lazyGCPClientProvider{clients: clients},
				config:         &ModuleConfig{Project: testProject, Zone: testZone},
			}
			env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
			env.RegisterActivity(ga.CheckRepairEvent)
			encoded, err := env.ExecuteActivity(ga.CheckRepairEvent, checkRepairEventArgs{
				InstanceName: "test-instance",
				Zone:         tc.zone,
				Since:        time.Date(2026, 11, 6, 7, 0, 0, 0, time.FixedZone("test-offset", -5*60*60)),
			})
			if service.called.Load() == tc.missingClient {
				t.Errorf("logging API called = %v, want %v", service.called.Load(), !tc.missingClient)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				if tc.apiErr != nil && !strings.Contains(err.Error(), "logs access denied") {
					t.Errorf("error = %v, want logging API cause", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var result checkRepairEventResult
			if err := encoded.Get(&result); err != nil {
				t.Fatal(err)
			}
		})
	}
}
