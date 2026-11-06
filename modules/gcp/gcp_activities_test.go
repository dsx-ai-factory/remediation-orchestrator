// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gcp

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	compute "cloud.google.com/go/compute/apiv1"
	"cloud.google.com/go/compute/apiv1/computepb"
	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/dsx-ai-factory/remediation-orchestrator/integration/sim/gcpsim"
)

const (
	testProject = "test-project"
	testZone    = "test-zone"
)

// newTestActivities stands up a GCP simulator behind httptest and wires it into
// a gcpActivities whose clients talk to that simulator. The returned simulator
// lets each test pre-populate reservation/block/sub-block/instance state.
func newTestActivities(t *testing.T, log *slog.Logger, instances []*gcpsim.GCPSimulatorInstance) (*gcpActivities, *gcpsim.GCPSimulator) {
	t.Helper()

	sim := gcpsim.NewGCPSimulator(log, instances)
	server := httptest.NewServer(sim)
	t.Cleanup(server.Close)

	opts := []option.ClientOption{
		option.WithEndpoint(server.URL),
		option.WithoutAuthentication(),
	}

	ctx := context.Background()

	instancesClient, err := compute.NewInstancesRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("failed to create instances client: %v", err)
	}
	t.Cleanup(func() { _ = instancesClient.Close() })

	reservationsClient, err := compute.NewReservationsRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("failed to create reservations client: %v", err)
	}
	t.Cleanup(func() { _ = reservationsClient.Close() })

	reservationBlocksClient, err := compute.NewReservationBlocksRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("failed to create reservation blocks client: %v", err)
	}
	t.Cleanup(func() { _ = reservationBlocksClient.Close() })

	reservationSubBlocksClient, err := compute.NewReservationSubBlocksRESTClient(ctx, opts...)
	if err != nil {
		t.Fatalf("failed to create reservation sub-blocks client: %v", err)
	}
	t.Cleanup(func() { _ = reservationSubBlocksClient.Close() })

	clients := &gcpClients{
		instancesClient:            instancesClient,
		reservationsClient:         reservationsClient,
		reservationBlocksClient:    reservationBlocksClient,
		reservationSubBlocksClient: reservationSubBlocksClient,
	}
	ga := &gcpActivities{
		clientProvider: &lazyGCPClientProvider{clients: clients},
		config: &ModuleConfig{
			Project:              testProject,
			Zone:                 testZone,
			ReservationProject:   testProject,
			ReservationProjectID: "123456789012",
		},
	}
	return ga, sim
}

func TestReportHostAsFaultySendsStableRequestIDAndMultipleReasons(t *testing.T) {
	t.Parallel()
	log := slogt.New(t)
	ga, sim := newTestActivities(t, log, []*gcpsim.GCPSimulatorInstance{
		gcpsim.NewGCPSimulatorInstance("test-instance", "n1-standard-1", []computepb.Instance_Status{computepb.Instance_RUNNING}, nil),
	})

	const requestID = "123e4567-e89b-42d3-a456-426614174000"
	args := reportHostAsFaultyArgs{
		InstanceName: "test-instance",
		Zone:         testZone,
		RequestID:    requestID,
		FaultReasons: []reportHostAsFaultyReason{
			{
				Behavior:    computepb.InstancesReportHostAsFaultyRequestFaultReason_UNRECOVERABLE_GPU_ERROR,
				Description: "log_path:gs://repair-logs/first.log.gz\nsignature: first",
			},
			{
				Behavior:    computepb.InstancesReportHostAsFaultyRequestFaultReason_PERFORMANCE,
				Description: "log_path:gs://repair-logs/second.log.gz\nsignature: second",
			},
		},
	}

	var suite testsuite.WorkflowTestSuite
	activityEnv := suite.NewTestActivityEnvironment()
	activityEnv.RegisterActivity(ga.ReportHostAsFaulty)
	if _, err := activityEnv.ExecuteActivity(ga.ReportHostAsFaulty, args); err != nil {
		t.Fatalf("ReportHostAsFaulty() error = %v", err)
	}

	request, gotRequestID := sim.LastReportHostAsFaultyRequest()
	if gotRequestID != requestID {
		t.Errorf("request ID = %q, want %q", gotRequestID, requestID)
	}
	if request == nil || len(request.GetFaultReasons()) != 2 {
		t.Fatalf("fault reasons = %#v, want 2", request.GetFaultReasons())
	}
	if got := strings.Split(request.GetFaultReasons()[0].GetDescription(), "\n")[0]; got != "log_path:gs://repair-logs/first.log.gz" {
		t.Errorf("first description line = %q", got)
	}
	if got := strings.Split(request.GetFaultReasons()[1].GetDescription(), "\n")[0]; got != "log_path:gs://repair-logs/second.log.gz" {
		t.Errorf("second description line = %q", got)
	}
}

func TestConvertComputePBInstanceToMaintenanceEventIncludesMaintenanceReasons(t *testing.T) {
	event := convertComputePBInstanceToMaintenanceEvent(&computepb.UpcomingMaintenance{
		MaintenanceStatus:  proto.String(computepb.UpcomingMaintenance_PENDING.String()),
		Type:               proto.String(computepb.UpcomingMaintenance_UNSCHEDULED.String()),
		MaintenanceReasons: []string{"FAILURE_NVLINK", "PLANNED_UPDATE"},
	})

	want := []string{"FAILURE_NVLINK", "PLANNED_UPDATE"}
	if got := event.MaintenanceReasons; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("MaintenanceReasons = %v, want %v", got, want)
	}
}

func TestReportFaultySubBlock(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		status                int
		response              string
		wantAlreadyInProgress bool
	}{
		{
			name:     "submits immediate switch fault report",
			status:   http.StatusOK,
			response: `{"name":"operation-1","status":"PENDING"}`,
		},
		{
			name:                  "accepts report already in progress",
			status:                http.StatusPreconditionFailed,
			response:              `{"error":{"code":412,"message":"REPORT_FAULTY_SUBBLOCK_ALREADY_EXISTS: report is already ongoing"}}`,
			wantAlreadyInProgress: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotRequest computepb.ReservationSubBlocksReportFaultyRequest
			var gotPath, gotRequestID string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				gotRequestID = r.URL.Query().Get("requestId")
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("reading request body: %v", err)
				}
				if err := protojson.Unmarshal(body, &gotRequest); err != nil {
					t.Errorf("unmarshalling request body: %v", err)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.response))
			}))
			t.Cleanup(server.Close)

			client, err := compute.NewReservationSubBlocksRESTClient(context.Background(),
				option.WithEndpoint(server.URL),
				option.WithoutAuthentication(),
			)
			if err != nil {
				t.Fatalf("creating reservation sub-blocks client: %v", err)
			}
			t.Cleanup(func() { _ = client.Close() })

			ga := &gcpActivities{
				clientProvider: &lazyGCPClientProvider{clients: &gcpClients{reservationSubBlocksClient: client}},
				config: &ModuleConfig{
					Project:            testProject,
					Zone:               testZone,
					ReservationProject: "reservation-project",
				},
			}
			var suite testsuite.WorkflowTestSuite
			activityEnv := suite.NewTestActivityEnvironment()
			activityEnv.RegisterActivity(ga.ReportFaultySubBlock)

			encoded, err := activityEnv.ExecuteActivity(ga.ReportFaultySubBlock, reportFaultySubBlockArgs{
				Reservation:        "reservation-1",
				Block:              "block-0001",
				SubBlock:           "subblock-0001",
				ReservationProject: "reservation-project",
				FailureComponent:   "NVLINK_SWITCH",
				Behavior:           "SWITCH_FAILURE",
				Description:        "switch connectivity failed",
				RequestID:          "00000000-0000-4000-8000-000000000001",
			})
			if err != nil {
				t.Fatalf("ReportFaultySubBlock() error = %v", err)
			}
			var result reportFaultySubBlockResult
			if err := encoded.Get(&result); err != nil {
				t.Fatalf("failed to decode result: %v", err)
			}
			if result.AlreadyInProgress != tc.wantAlreadyInProgress {
				t.Errorf("AlreadyInProgress = %v, want %v", result.AlreadyInProgress, tc.wantAlreadyInProgress)
			}
			wantPath := []string{
				"", "compute", "v1",
				"projects", "reservation-project",
				"zones", testZone,
				"reservations", "reservation-1",
				"reservationBlocks", "block-0001",
				"reservationSubBlocks", "subblock-0001",
				"reportFaulty",
			}
			if got := strings.Split(gotPath, "/"); !slices.Equal(got, wantPath) {
				t.Errorf("request path components = %q, want %q", got, wantPath)
			}
			if gotRequestID != "00000000-0000-4000-8000-000000000001" {
				t.Errorf("requestId = %q", gotRequestID)
			}
			if gotRequest.GetDisruptionSchedule() != "IMMEDIATE" || gotRequest.GetFailureComponent() != "NVLINK_SWITCH" {
				t.Errorf("request = %+v", &gotRequest)
			}
			if reasons := gotRequest.GetFaultReasons(); len(reasons) != 1 || reasons[0].GetBehavior() != "SWITCH_FAILURE" || reasons[0].GetDescription() != "switch connectivity failed" {
				t.Errorf("fault reasons = %+v", reasons)
			}
		})
	}
}

func TestPerformMaintenanceReconcilesConcurrentMaintenanceStart(t *testing.T) {
	tests := []struct {
		name              string
		maintenanceStatus string
		apiStatus         int
		apiResponse       string
		wantDescribe      bool
		wantErr           bool
	}{
		{
			name:              "maintenance became ongoing",
			maintenanceStatus: computepb.UpcomingMaintenance_ONGOING.String(),
			apiStatus:         http.StatusServiceUnavailable,
			apiResponse:       `{"error":{"code":503,"message":"There is no reschedulable upcoming maintenance.","errors":[{"reason":"resourceMigration"}]}}`,
			wantDescribe:      true,
		},
		{
			name:              "maintenance remains pending",
			maintenanceStatus: computepb.UpcomingMaintenance_PENDING.String(),
			apiStatus:         http.StatusServiceUnavailable,
			apiResponse:       `{"error":{"code":503,"message":"There is no reschedulable upcoming maintenance.","errors":[{"reason":"resourceMigration"}]}}`,
			wantDescribe:      true,
			wantErr:           true,
		},
		{
			name:              "authorization error is not reconciled",
			maintenanceStatus: computepb.UpcomingMaintenance_ONGOING.String(),
			apiStatus:         http.StatusForbidden,
			apiResponse:       `{"error":{"code":403,"message":"Permission denied.","errors":[{"reason":"forbidden"}]}}`,
			wantErr:           true,
		},
		{
			name:              "transient API error is not reconciled",
			maintenanceStatus: computepb.UpcomingMaintenance_ONGOING.String(),
			apiStatus:         http.StatusServiceUnavailable,
			apiResponse:       `{"error":{"code":503,"message":"Backend unavailable.","errors":[{"reason":"backendError"}]}}`,
			wantErr:           true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getRequests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodPost:
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tt.apiStatus)
					_, _ = w.Write([]byte(tt.apiResponse))
				case http.MethodGet:
					getRequests++
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"name":"test-instance","resourceStatus":{"upcomingMaintenance":{"maintenanceStatus":"` + tt.maintenanceStatus + `","canReschedule":false,"type":"UNSCHEDULED"}}}`))
				default:
					http.Error(w, "unexpected method", http.StatusMethodNotAllowed)
				}
			}))
			t.Cleanup(server.Close)

			instancesClient, err := compute.NewInstancesRESTClient(context.Background(),
				option.WithEndpoint(server.URL),
				option.WithoutAuthentication(),
			)
			if err != nil {
				t.Fatalf("failed to create instances client: %v", err)
			}
			t.Cleanup(func() { _ = instancesClient.Close() })

			ga := &gcpActivities{
				clientProvider: &lazyGCPClientProvider{clients: &gcpClients{instancesClient: instancesClient}},
				config:         &ModuleConfig{Project: testProject, Zone: testZone},
			}

			var suite testsuite.WorkflowTestSuite
			activityEnv := suite.NewTestActivityEnvironment()
			activityEnv.RegisterActivity(ga.PerformMaintenance)

			_, err = activityEnv.ExecuteActivity(ga.PerformMaintenance, performMaintenanceArgs{InstanceName: "test-instance"})
			if got := getRequests > 0; got != tt.wantDescribe {
				t.Errorf("DescribeInstance called = %v, want %v", got, tt.wantDescribe)
			}
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), "failed to perform maintenance") {
					t.Fatalf("error = %q, want PerformMaintenance failure", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestReservationSubblockAffinityFilterUsesProjectID(t *testing.T) {
	got := reservationSubblockAffinityFilter(
		"123456789012",
		"example-reservation",
		"example-reservation-block-0001",
		"example-reservation-block-0001-subblock-0001",
	)
	want := `reservationAffinity.values:"projects/123456789012/reservations/example-reservation/reservationBlocks/example-reservation-block-0001/reservationSubBlocks/example-reservation-block-0001-subblock-0001"`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCheckDomainInfraHealthy(t *testing.T) {
	// A minimal stand-in so the simulator does not inject its default instance
	// fixtures, which would pollute tests that count instances.
	stubInstance := func() []*gcpsim.GCPSimulatorInstance {
		return []*gcpsim.GCPSimulatorInstance{
			gcpsim.NewGCPSimulatorInstance("stub-instance", "", []computepb.Instance_Status{computepb.Instance_RUNNING}, nil),
		}
	}

	tests := []struct {
		name         string
		subBlock     *computepb.ReservationSubBlock
		addSubBlock  bool
		args         checkDomainInfraHealthyArgs
		wantErr      bool
		errSubstring string
	}{
		{
			name:        "healthy infra",
			addSubBlock: true,
			subBlock: &computepb.ReservationSubBlock{
				Name: proto.String("subblock-0001"),
				HealthInfo: &computepb.ReservationSubBlockHealthInfo{
					HealthyInfraCount: proto.Int32(1),
				},
			},
			args: checkDomainInfraHealthyArgs{
				Zone:        testZone,
				Reservation: "reservation-1",
				Block:       "block-0001",
				SubBlock:    "subblock-0001",
			},
		},
		{
			name:        "no healthy infra",
			addSubBlock: true,
			subBlock: &computepb.ReservationSubBlock{
				Name: proto.String("subblock-0001"),
				HealthInfo: &computepb.ReservationSubBlockHealthInfo{
					HealthyInfraCount: proto.Int32(0),
				},
			},
			args: checkDomainInfraHealthyArgs{
				Zone:        testZone,
				Reservation: "reservation-1",
				Block:       "block-0001",
				SubBlock:    "subblock-0001",
			},
			wantErr:      true,
			errSubstring: "infra repair is not complete",
		},
		{
			name:        "missing health info treated as zero",
			addSubBlock: true,
			subBlock: &computepb.ReservationSubBlock{
				Name: proto.String("subblock-0001"),
			},
			args: checkDomainInfraHealthyArgs{
				Zone:        testZone,
				Reservation: "reservation-1",
				Block:       "block-0001",
				SubBlock:    "subblock-0001",
			},
			wantErr:      true,
			errSubstring: "infra repair is not complete",
		},
		{
			name:        "sub-block not found",
			addSubBlock: false,
			args: checkDomainInfraHealthyArgs{
				Zone:        testZone,
				Reservation: "reservation-1",
				Block:       "block-0001",
				SubBlock:    "missing-subblock",
			},
			wantErr:      true,
			errSubstring: "failed to describe reservation sub-block",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := slogt.New(t)
			ga, sim := newTestActivities(t, log, stubInstance())

			if tt.addSubBlock {
				sim.AddSubBlock(testProject, testZone, tt.args.Reservation, tt.args.Block, tt.subBlock.GetName(), tt.subBlock)
			}

			var env testsuite.WorkflowTestSuite
			activityEnv := env.NewTestActivityEnvironment()
			activityEnv.RegisterActivity(ga.CheckDomainInfraHealthy)

			_, err := activityEnv.ExecuteActivity(ga.CheckDomainInfraHealthy, tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if tt.errSubstring != "" && !strings.Contains(err.Error(), tt.errSubstring) {
					t.Errorf("error %q does not contain %q", err.Error(), tt.errSubstring)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestGetSubblocksWithMaintenanceEvents(t *testing.T) {
	// Each sub-block below receives an explicitly associated instance so the
	// provider's affinity filter cannot match unrelated resources.
	instanceFixture := func() []*gcpsim.GCPSimulatorInstance {
		return []*gcpsim.GCPSimulatorInstance{
			gcpsim.NewGCPSimulatorInstance("stub-instance", "", []computepb.Instance_Status{computepb.Instance_RUNNING}, nil),
		}
	}

	pendingMaintenance := &computepb.GroupMaintenanceInfo{
		UpcomingGroupMaintenance: &computepb.UpcomingMaintenance{
			MaintenanceStatus:     proto.String(computepb.UpcomingMaintenance_PENDING.String()),
			Type:                  proto.String(computepb.UpcomingMaintenance_SCHEDULED.String()),
			CanReschedule:         proto.Bool(false),
			LatestWindowStartTime: proto.String("2026-05-01T08:00:00Z"),
			WindowStartTime:       proto.String("2026-05-01T10:00:00Z"),
			WindowEndTime:         proto.String("2026-05-01T12:00:00Z"),
		},
	}
	unscheduledPendingMaintenance := &computepb.GroupMaintenanceInfo{
		UpcomingGroupMaintenance: &computepb.UpcomingMaintenance{
			MaintenanceStatus: proto.String(computepb.UpcomingMaintenance_PENDING.String()),
			Type:              proto.String(computepb.UpcomingMaintenance_UNSCHEDULED.String()),
		},
	}
	ongoingMaintenance := &computepb.GroupMaintenanceInfo{
		UpcomingGroupMaintenance: &computepb.UpcomingMaintenance{
			MaintenanceStatus: proto.String(computepb.UpcomingMaintenance_ONGOING.String()),
			Type:              proto.String(computepb.UpcomingMaintenance_SCHEDULED.String()),
		},
	}

	type subBlockFixture struct {
		reservation, block, subBlock string
		sb                           *computepb.ReservationSubBlock
	}

	tests := []struct {
		name   string
		filter string

		instances []*gcpsim.GCPSimulatorInstance
		// If non-nil, adds a reservation -> block -> sub-blocks hierarchy.
		reservations map[string][]string // reservation -> blocks
		subBlocks    []subBlockFixture
		wantCount    int
		wantNames    []string
	}{
		{
			name:      "no reservations returns empty",
			instances: instanceFixture(),
			wantCount: 0,
		},
		{
			name:      "sub-block without maintenance is skipped",
			instances: instanceFixture(),
			reservations: map[string][]string{
				"reservation-1": {"block-0001"},
			},
			subBlocks: []subBlockFixture{
				{
					reservation: "reservation-1",
					block:       "block-0001",
					subBlock:    "subblock-0001",
					sb: &computepb.ReservationSubBlock{
						Name: proto.String("subblock-0001"),
					},
				},
			},
			wantCount: 0,
		},
		{
			name:      "ongoing maintenance yields one result",
			instances: instanceFixture(),
			reservations: map[string][]string{
				"reservation-1": {"block-0001"},
			},
			subBlocks: []subBlockFixture{
				{
					reservation: "reservation-1",
					block:       "block-0001",
					subBlock:    "subblock-0001",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0001"),
						ReservationSubBlockMaintenance: ongoingMaintenance,
					},
				},
			},
			wantCount: 1,
			wantNames: []string{"subblock-0001"},
		},
		{
			name:      "pending maintenance yields one result",
			instances: instanceFixture(),
			reservations: map[string][]string{
				"reservation-1": {"block-0001"},
			},
			subBlocks: []subBlockFixture{
				{
					reservation: "reservation-1",
					block:       "block-0001",
					subBlock:    "subblock-0001",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0001"),
						Count:                          proto.Int32(18),
						ReservationSubBlockMaintenance: pendingMaintenance,
					},
				},
			},
			wantCount: 1,
			wantNames: []string{"subblock-0001"},
		},
		{
			name:      "mixed statuses are returned",
			instances: instanceFixture(),
			reservations: map[string][]string{
				"reservation-1": {"block-0001"},
				"reservation-2": {"block-0002"},
			},
			subBlocks: []subBlockFixture{
				{
					reservation: "reservation-1",
					block:       "block-0001",
					subBlock:    "subblock-0001",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0001"),
						ReservationSubBlockMaintenance: pendingMaintenance,
					},
				},
				{
					reservation: "reservation-1",
					block:       "block-0001",
					subBlock:    "subblock-0002",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0002"),
						ReservationSubBlockMaintenance: ongoingMaintenance,
					},
				},
				{
					reservation: "reservation-2",
					block:       "block-0002",
					subBlock:    "subblock-0003",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0003"),
						ReservationSubBlockMaintenance: pendingMaintenance,
					},
				},
			},
			wantCount: 3,
			wantNames: []string{"subblock-0001", "subblock-0002", "subblock-0003"},
		},
		{
			name:      "sub-block maintenance filter yields matching sub-block",
			instances: instanceFixture(),
			filter:    `((reservationSubBlockMaintenance.upcomingGroupMaintenance.type = "UNSCHEDULED") OR (reservationSubBlockMaintenance.upcomingGroupMaintenance.type = "MULTIPLE")) AND (reservationSubBlockMaintenance.upcomingGroupMaintenance.maintenanceStatus = "PENDING")`,
			reservations: map[string][]string{
				"reservation-1": {"block-0001"},
				"reservation-2": {"block-0002"},
				"reservation-3": {"block-0003"},
			},
			subBlocks: []subBlockFixture{
				{
					reservation: "reservation-1",
					block:       "block-0001",
					subBlock:    "subblock-0001",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0001"),
						ReservationSubBlockMaintenance: unscheduledPendingMaintenance,
					},
				},
				{
					reservation: "reservation-2",
					block:       "block-0002",
					subBlock:    "subblock-0002",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0002"),
						ReservationSubBlockMaintenance: pendingMaintenance,
					},
				},
				{
					reservation: "reservation-3",
					block:       "block-0003",
					subBlock:    "subblock-0003",
					sb: &computepb.ReservationSubBlock{
						Name:                           proto.String("subblock-0003"),
						ReservationSubBlockMaintenance: ongoingMaintenance,
					},
				},
			},
			wantCount: 1,
			wantNames: []string{"subblock-0001"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := slogt.New(t)
			ga, sim := newTestActivities(t, log, tt.instances)

			for reservation, blocks := range tt.reservations {
				res := &computepb.Reservation{
					Name: proto.String(reservation),
				}
				sim.AddReservation(testProject, testZone, res)
				for _, block := range blocks {
					sim.AddBlock(testProject, testZone, reservation, &computepb.ReservationBlock{
						Name: proto.String(block),
					})
				}
			}
			for _, sb := range tt.subBlocks {
				sim.AddSubBlock(testProject, testZone, sb.reservation, sb.block, sb.subBlock, sb.sb)
			}
			if len(tt.subBlocks) > 0 {
				seed := sim.Snapshot()
				seed.Instances = nil
				for i, sb := range tt.subBlocks {
					seed.Instances = append(seed.Instances, gcpsim.InstanceSeed{Project: testProject, Zone: testZone, Resource: &computepb.Instance{
						Name: proto.String(fmt.Sprintf("associated-instance-%d", i)), Status: proto.String("RUNNING"),
						ReservationAffinity: &computepb.ReservationAffinity{Values: []string{fmt.Sprintf("projects/123456789012/reservations/%s/reservationBlocks/%s/reservationSubBlocks/%s", sb.reservation, sb.block, sb.subBlock)}},
					}})
				}
				if err := sim.Reset(seed); err != nil {
					t.Fatal(err)
				}
			}

			var env testsuite.WorkflowTestSuite
			activityEnv := env.NewTestActivityEnvironment()
			activityEnv.RegisterActivity(ga.GetSubblocksWithMaintenanceEvents)

			encoded, err := activityEnv.ExecuteActivity(ga.GetSubblocksWithMaintenanceEvents, getSubblocksWithMaintenanceEventsArgs{
				Filter: tt.filter,
			})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			var result getSubblocksWithMaintenanceEventsResult
			if err := encoded.Get(&result); err != nil {
				t.Fatalf("failed to decode result: %v", err)
			}
			if got := len(result.SubblockMaintenanceEvents); got != tt.wantCount {
				t.Fatalf("got %d events, want %d: %+v", got, tt.wantCount, result.SubblockMaintenanceEvents)
			}
			if tt.wantNames != nil {
				got := make(map[string]struct{}, len(result.SubblockMaintenanceEvents))
				for _, ev := range result.SubblockMaintenanceEvents {
					if ev.SubblockInfo == nil {
						t.Fatalf("SubblockInfo unexpectedly nil in %+v", ev)
					}
					got[ev.SubblockInfo.Name] = struct{}{}
				}
				for _, want := range tt.wantNames {
					if _, ok := got[want]; !ok {
						t.Errorf("expected sub-block %q in results, got %v", want, got)
					}
				}
			}
		})
	}
}
