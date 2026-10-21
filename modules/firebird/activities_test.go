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
	"errors"
	"strings"
	"testing"
	"time"

	v1 "github.com/firebird-dc/firebird-proto-contracts/gen/go"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestParseUpdatedSincePreservesParseError(t *testing.T) {
	t.Parallel()
	_, err := parseUpdatedSince("not-a-timestamp")
	if err == nil || !strings.Contains(err.Error(), "`updated_since` must use RFC3339 format") {
		t.Fatalf("parseUpdatedSince() error = %v", err)
	}
	var parseErr *time.ParseError
	if !errors.As(err, &parseErr) {
		t.Fatalf("parseUpdatedSince() error does not wrap *time.ParseError: %v", err)
	}
}

func TestMaintenanceStatus(t *testing.T) {
	t.Parallel()
	tests := []struct {
		input   string
		want    v1.MaintenanceEventListStatusFilterEnum_MaintenanceEventListStatusFilter
		wantErr bool
	}{
		{input: "", want: v1.MaintenanceEventListStatusFilterEnum_ALL},
		{input: "all", want: v1.MaintenanceEventListStatusFilterEnum_ALL},
		{input: "active", want: v1.MaintenanceEventListStatusFilterEnum_ACTIVE},
		{input: "cleared", want: v1.MaintenanceEventListStatusFilterEnum_CLEARED},
		{input: "requested", want: v1.MaintenanceEventListStatusFilterEnum_REQUESTED},
		{input: "open", want: v1.MaintenanceEventListStatusFilterEnum_OPEN},
		{input: "unknown", wantErr: true},
	}
	for _, test := range tests {
		test := test
		t.Run(test.input, func(t *testing.T) {
			t.Parallel()
			got, err := maintenanceStatus(test.input)
			if (err != nil) != test.wantErr {
				t.Fatalf("maintenanceStatus(%q) error = %v, wantErr %t", test.input, err, test.wantErr)
			}
			if got != test.want {
				t.Fatalf("maintenanceStatus(%q) = %v, want %v", test.input, got, test.want)
			}
		})
	}
}

type staticClientAcquirer struct {
	client *client
}

func (p *staticClientAcquirer) acquire(context.Context, ModuleConfig) (*clientLease, error) {
	return &clientLease{client: p.client, release: func() {}}, nil
}

type fakeProjectService struct {
	responses []*v1.ListProjectsResponse
	index     int
}

func (f *fakeProjectService) ListProjects(context.Context, *v1.ListProjectsRequest, ...grpc.CallOption) (*v1.ListProjectsResponse, error) {
	response := f.responses[f.index]
	f.index++
	return response, nil
}

type fakeBMService struct {
	listResponses       []*v1.ListBMsResponse
	listIndex           int
	tenantListResponses []*v1.ListBMsResponse
	getResponse         *v1.BMResponse
	powerResponse       *v1.OperationResponse
}

func (f *fakeBMService) ListBMs(context.Context, *v1.ListBMsRequest, ...grpc.CallOption) (*v1.ListBMsResponse, error) {
	response := f.listResponses[f.listIndex]
	f.listIndex++
	return response, nil
}

func (f *fakeBMService) ListTenantBMs(context.Context, *v1.ListTenantBMsRequest, ...grpc.CallOption) (*v1.ListBMsResponse, error) {
	response := f.tenantListResponses[0]
	f.tenantListResponses = f.tenantListResponses[1:]
	return response, nil
}

func (f *fakeBMService) GetBM(context.Context, *v1.GetBMRequest, ...grpc.CallOption) (*v1.BMResponse, error) {
	return f.getResponse, nil
}

func (f *fakeBMService) PowerOnBM(context.Context, *v1.PowerControlBMRequest, ...grpc.CallOption) (*v1.OperationResponse, error) {
	return f.powerResponse, nil
}

func (f *fakeBMService) PowerOffBM(context.Context, *v1.PowerControlBMRequest, ...grpc.CallOption) (*v1.OperationResponse, error) {
	return f.powerResponse, nil
}

func (f *fakeBMService) RebootBM(context.Context, *v1.PowerControlBMRequest, ...grpc.CallOption) (*v1.OperationResponse, error) {
	return f.powerResponse, nil
}

type fakeOperationService struct {
	operations []*v1.Operation
	errors     []error
	index      int
}

func (f *fakeOperationService) GetOperation(context.Context, *v1.GetOperationRequest, ...grpc.CallOption) (*v1.OperationResponse, error) {
	index := f.index
	f.index++
	if index < len(f.errors) && f.errors[index] != nil {
		return nil, f.errors[index]
	}
	return &v1.OperationResponse{Operation: f.operations[index]}, nil
}

func TestProjectAndBMPaginationResolution(t *testing.T) {
	t.Parallel()
	projects := &fakeProjectService{responses: []*v1.ListProjectsResponse{
		{Projects: []*v1.Project{{Id: "project.other", Name: "other"}}, NextPageToken: "next"},
		{Projects: []*v1.Project{{Id: "project.default", Name: "DeFaUlT"}}},
	}}
	bms := &fakeBMService{listResponses: []*v1.ListBMsResponse{
		{Items: []*v1.BM{{Id: "bm.other", Name: "other"}}, NextPageToken: "next-bm"},
		{Items: []*v1.BM{{Id: "bm.target", Name: "TaRgEt"}}},
	}}
	client := &client{projects: projects, bms: bms, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})

	projectID, bmID, err := a.resolveBM(context.Background(), client, ModuleConfig{DefaultProject: "default"}, "", "target")
	if err != nil {
		t.Fatalf("resolveBM() error = %v", err)
	}
	if projectID != "project.default" || bmID != "bm.target" {
		t.Fatalf("resolveBM() = %q, %q", projectID, bmID)
	}
}

func TestBMIDWithoutProjectUsesTenantProject(t *testing.T) {
	t.Parallel()
	const (
		bmID      = "bm.01KNCC5V32EP9N06MESYWWXB4S"
		projectID = "project.01KNCC5V32EP9N06MESYWWXB4R"
	)
	bms := &fakeBMService{tenantListResponses: []*v1.ListBMsResponse{
		{
			Items:         []*v1.BM{{Id: "bm.01KNCC5V32EP9N06MESYWWXB4T", ProjectId: "project.01KNCC5V32EP9N06MESYWWXB4Q"}},
			NextPageToken: "next",
		},
		{Items: []*v1.BM{{Id: bmID, ProjectId: projectID}}},
	}}
	client := &client{bms: bms, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})

	gotProject, gotBM, err := a.resolveBM(context.Background(), client, ModuleConfig{DefaultProject: "default"}, "", bmID)
	if err != nil {
		t.Fatalf("resolveBM() error = %v", err)
	}
	if gotProject != projectID || gotBM != bmID {
		t.Fatalf("resolveBM() = %q, %q, want %q, %q", gotProject, gotBM, projectID, bmID)
	}
}

func TestPaginationRejectsRepeatedToken(t *testing.T) {
	t.Parallel()
	projects := &fakeProjectService{responses: []*v1.ListProjectsResponse{
		{NextPageToken: "same"},
		{NextPageToken: "same"},
	}}
	client := &client{projects: projects, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})
	_, err := a.resolveProject(context.Background(), client, ModuleConfig{}, "missing")
	if err == nil || !strings.Contains(err.Error(), "repeated page token") {
		t.Fatalf("resolveProject() error = %v", err)
	}
}

func TestBMPaginationRejectsRepeatedToken(t *testing.T) {
	t.Parallel()
	bms := &fakeBMService{listResponses: []*v1.ListBMsResponse{
		{NextPageToken: "same"},
		{NextPageToken: "same"},
	}}
	client := &client{bms: bms, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})
	_, err := a.listProjectBMs(context.Background(), client, "project.test")
	if err == nil || !strings.Contains(err.Error(), "repeated page token") {
		t.Fatalf("listProjectBMs() error = %v", err)
	}
}

func TestValidFirebirdIDsPassThroughWithoutListing(t *testing.T) {
	t.Parallel()
	client := &client{requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})

	const projectID = "project.01KNCC5V32EP9N06MESYWWXB4R"
	gotProject, err := a.resolveProject(context.Background(), client, ModuleConfig{}, projectID)
	if err != nil || gotProject != projectID {
		t.Fatalf("resolveProject() = %q, %v", gotProject, err)
	}

	const bmID = "bm.01KNCC5V32EP9N06MESYWWXB4S"
	gotProject, gotBM, err := a.resolveBM(context.Background(), client, ModuleConfig{}, projectID, bmID)
	if err != nil || gotProject != projectID || gotBM != bmID {
		t.Fatalf("resolveBM() = %q, %q, %v", gotProject, gotBM, err)
	}
}

func TestResourceResolutionRejectsIDsOfTheWrongType(t *testing.T) {
	t.Parallel()
	client := &client{requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})

	const (
		projectID   = "project.01KNCC5V32EP9N06MESYWWXB4R"
		bmID        = "bm.01KNCC5V32EP9N06MESYWWXB4S"
		operationID = "operation.01KNCC5V32EP9N06MESYWWXB4T"
	)
	if _, err := a.resolveProject(context.Background(), client, ModuleConfig{}, bmID); err == nil ||
		!strings.Contains(err.Error(), "project ID or name") {
		t.Fatalf("resolveProject(wrong ID type) error = %v", err)
	}
	if _, _, err := a.resolveBM(context.Background(), client, ModuleConfig{}, projectID, operationID); err == nil ||
		!strings.Contains(err.Error(), "BM ID or name") {
		t.Fatalf("resolveBM(wrong ID type) error = %v", err)
	}
}

func TestCreateMaintenanceEventRequiresCode(t *testing.T) {
	t.Parallel()
	a := newActivities(&staticClientAcquirer{})
	_, err := a.createMaintenanceEvent(context.Background(), ModuleConfig{}, createMaintenanceEventArgs{
		BM:       "bm.01KNCC5V32EP9N06MESYWWXB4S",
		Severity: "S1_HIGH",
	})
	if err == nil || !strings.Contains(err.Error(), "code must not be empty") {
		t.Fatalf("createMaintenanceEvent() error = %v", err)
	}
}

func TestWaitOperationResetsConsecutiveFailuresAndUsesInjectedClock(t *testing.T) {
	t.Parallel()
	operations := &fakeOperationService{
		operations: []*v1.Operation{
			nil,
			{Id: "operation.1", Status: v1.OperationStatus_IN_PROGRESS},
			{Id: "operation.1", Status: v1.OperationStatus_COMPLETED},
		},
		errors: []error{status.Error(codes.Unavailable, "temporary")},
	}
	client := &client{operations: operations, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})
	now := time.Unix(100, 0)
	a.now = func() time.Time { return now }
	a.sleep = func(_ context.Context, delay time.Duration) error {
		now = now.Add(delay)
		return nil
	}
	heartbeats := 0
	a.heartbeat = func(context.Context, ...any) { heartbeats++ }

	result, err := a.waitOperation(context.Background(), ModuleConfig{OperationWaitTimeout: "10m"}, waitOperationArgs{OperationID: "operation.1"})
	if err != nil {
		t.Fatalf("waitOperation() error = %v", err)
	}
	if result.Operation.Status != "COMPLETED" {
		t.Fatalf("operation status = %q", result.Operation.Status)
	}
	if operations.index != 3 {
		t.Fatalf("polls = %d, want 3", operations.index)
	}
	if heartbeats != 3 {
		t.Fatalf("heartbeats = %d, want one after each poll", heartbeats)
	}
}

func TestWaitOperationStopsAfterFiveConsecutivePollingFailures(t *testing.T) {
	t.Parallel()
	operations := &fakeOperationService{
		errors: []error{
			status.Error(codes.DeadlineExceeded, "1"),
			status.Error(codes.Unavailable, "2"),
			status.Error(codes.Internal, "3"),
			status.Error(codes.Unknown, "4"),
			status.Error(codes.ResourceExhausted, "5"),
		},
	}
	client := &client{operations: operations, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})
	now := time.Unix(100, 0)
	a.now = func() time.Time { return now }
	a.sleep = func(_ context.Context, delay time.Duration) error {
		now = now.Add(delay)
		return nil
	}
	heartbeats := 0
	a.heartbeat = func(context.Context, ...any) { heartbeats++ }

	_, err := a.waitOperation(context.Background(), ModuleConfig{OperationWaitTimeout: "10m"}, waitOperationArgs{OperationID: "operation.1"})
	if err == nil || !strings.Contains(err.Error(), "5 consecutive") {
		t.Fatalf("waitOperation() error = %v", err)
	}
	if operations.index != 5 {
		t.Fatalf("polls = %d, want 5", operations.index)
	}
	if heartbeats != 5 {
		t.Fatalf("heartbeats = %d, want one after each failed poll", heartbeats)
	}
}

func TestWaitOperationTimeoutExplainsBackendMayContinue(t *testing.T) {
	t.Parallel()
	operations := &fakeOperationService{operations: []*v1.Operation{
		{Id: "operation.1", Status: v1.OperationStatus_IN_PROGRESS},
		{Id: "operation.1", Status: v1.OperationStatus_IN_PROGRESS},
	}}
	client := &client{operations: operations, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})
	now := time.Unix(100, 0)
	a.now = func() time.Time { return now }
	a.sleep = func(_ context.Context, delay time.Duration) error {
		now = now.Add(delay)
		return nil
	}
	a.heartbeat = func(context.Context, ...any) {}

	_, err := a.waitOperation(context.Background(), ModuleConfig{}, waitOperationArgs{
		OperationID: "operation.1",
		Timeout:     "3s",
	})
	if err == nil || !strings.Contains(err.Error(), "may continue in Firebird") {
		t.Fatalf("waitOperation() error = %v", err)
	}
}

func TestPowerWorkflowRejectsAlreadyOn(t *testing.T) {
	t.Parallel()
	projects := &fakeProjectService{responses: []*v1.ListProjectsResponse{{
		Projects: []*v1.Project{{Id: "project.default", Name: "default"}},
	}}}
	bms := &fakeBMService{
		listResponses: []*v1.ListBMsResponse{{Items: []*v1.BM{{Id: "bm.1", Name: "node"}}}},
		getResponse:   &v1.BMResponse{Bm: &v1.BM{Id: "bm.1", Name: "node", PowerState: v1.BMPowerStatus_ON}},
	}
	client := &client{projects: projects, bms: bms, requestTimeout: time.Second}
	a := newActivities(&staticClientAcquirer{client: client})
	_, err := a.powerBM(context.Background(), ModuleConfig{DefaultProject: "default"}, powerBMArgs{
		BM: "node", Action: "power_on",
	})
	if err == nil || !strings.Contains(err.Error(), "already powered on") {
		t.Fatalf("powerBM() error = %v", err)
	}
}
