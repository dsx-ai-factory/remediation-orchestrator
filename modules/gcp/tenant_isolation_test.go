// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package gcp

import (
	"context"
	"strconv"
	"testing"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
)

type gcpReservationSubBlockDiscoveryTestRun struct {
	tenantUUID           string
	reservationProject   string
	fakeReservations     []*fakeReservation
	store                cspdiscovereddomainsstore.CSPDiscoveredDomainsStore
	kg                   knowledge.Graph
	bcmInventoryProvider bcm.InventoryProvider
	listInstancesPage    listInstancesPageFunc
	insertErr            error
	upsertErr            error
}

func runGCPReservationSubBlockDiscovery(t *testing.T, run gcpReservationSubBlockDiscoveryTestRun) error {
	t.Helper()

	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	built := buildFakeReservationsData(run.fakeReservations)

	activities := &gcpCSPDiscoveryActivities{
		store:                run.store,
		kg:                   run.kg,
		bcmInventoryProvider: run.bcmInventoryProvider,
		listInstancesPage:    run.listInstancesPage,
	}
	env.RegisterActivityWithOptions(
		func(_ context.Context, _ listReservationsArgs) (*listReservationsResult, error) {
			return &listReservationsResult{Reservations: built.reservations}, nil
		},
		activity.RegisterOptions{Name: "gcp/list_reservations"},
	)
	env.RegisterActivityWithOptions(
		func(_ context.Context, args listReservationBlocksArgs) (*listReservationBlocksResult, error) {
			return &listReservationBlocksResult{ReservationBlocks: built.blocks[args.Reservation]}, nil
		},
		activity.RegisterOptions{Name: "gcp/list_reservation_blocks"},
	)
	env.RegisterActivityWithOptions(
		func(_ context.Context, args listReservationSubBlocksArgs) (*listReservationSubBlocksResult, error) {
			return &listReservationSubBlocksResult{ReservationSubBlocks: built.subBlocks[args.Reservation+"/"+args.Block]}, nil
		},
		activity.RegisterOptions{Name: "gcp/list_reservation_sub_blocks"},
	)
	env.RegisterActivityWithOptions(
		func(ctx context.Context, args insertGcpCSPDomainSnapshotArgs) (*struct{}, error) {
			if run.insertErr != nil {
				return nil, run.insertErr
			}
			return activities.insertGcpCSPDomainSnapshot(ctx, args)
		},
		activity.RegisterOptions{Name: "gcp/insert_gcp_csp_domain_snapshot"},
	)
	env.RegisterActivityWithOptions(
		func(ctx context.Context, args upsertGcpCSPDiscoveredDomainsArgs) (*struct{}, error) {
			if run.upsertErr != nil {
				return nil, run.upsertErr
			}
			return activities.upsertGcpCSPDiscoveredDomains(ctx, args)
		},
		activity.RegisterOptions{Name: "gcp/upsert_gcp_csp_discovered_domains"},
	)

	m := &Module{config: &ModuleConfig{ReservationProject: run.reservationProject}}
	m.listReservationsFn = temporalutil.NewExecuteActivityFunc[listReservationsArgs, listReservationsResult](
		"gcp", "list_reservations", nil, temporalutil.DefaultFastTimeout)
	m.listReservationBlocksFn = temporalutil.NewExecuteActivityFunc[listReservationBlocksArgs, listReservationBlocksResult](
		"gcp", "list_reservation_blocks", nil, temporalutil.DefaultFastTimeout)
	m.listReservationSubBlocksFn = temporalutil.NewExecuteActivityFunc[listReservationSubBlocksArgs, listReservationSubBlocksResult](
		"gcp", "list_reservation_sub_blocks", nil, temporalutil.DefaultFastTimeout)
	m.insertGcpCSPDomainSnapshotFn = temporalutil.NewExecuteActivityFunc[insertGcpCSPDomainSnapshotArgs, struct{}](
		"gcp", "insert_gcp_csp_domain_snapshot", nil, temporalutil.DefaultFastTimeout)
	m.upsertGcpCSPDiscoveredDomainsFn = temporalutil.NewExecuteActivityFunc[upsertGcpCSPDiscoveredDomainsArgs, struct{}](
		"gcp", "upsert_gcp_csp_discovered_domains", nil, temporalutil.DefaultFastTimeout)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		if run.tenantUUID != "" {
			ctx = tenantcontext.WithTenantUUID(ctx, run.tenantUUID)
		}
		return m.discoverGcpReservationSubBlocks(ctx)
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	return env.GetWorkflowError()
}

type gcpTenantIsolationFixture struct {
	reservationProject string
	reservation        string
	block              string
	subBlock           string
	hostCount          int32
	topologyProject    string
	zone               string
	hostname           string
	instanceID         uint64
	instanceName       string
	physicalHost       string
	serial             string
}

func (f gcpTenantIsolationFixture) discoveryRun(
	tenantUUID string,
	store cspdiscovereddomainsstore.CSPDiscoveredDomainsStore,
	kg knowledge.Graph,
) gcpReservationSubBlockDiscoveryTestRun {
	zoneURL := "https://www.googleapis.com/compute/v1/projects/" + f.topologyProject + "/zones/" + f.zone // oss-allow: private-surface fictitious public-shape fixture
	instanceSelfLink := "projects/" + f.topologyProject + "/zones/" + f.zone + "/instances/" + strconv.FormatUint(f.instanceID, 10)
	nodeUUID := "node-" + f.serial
	return gcpReservationSubBlockDiscoveryTestRun{
		tenantUUID:         tenantUUID,
		reservationProject: f.reservationProject,
		fakeReservations: []*fakeReservation{{
			name: f.reservation,
			blocks: []*fakeBlock{{
				name: f.block,
				subBlocks: []*fakeSubBlock{{
					name:             f.subBlock,
					count:            f.hostCount,
					healthyHostCount: f.hostCount,
					healthStatus:     "HEALTHY",
				}},
			}},
		}},
		store: store,
		kg:    kg,
		bcmInventoryProvider: testGCPBCMInventoryProvider{
			nodes: []bcm.NodeWithCloudSettings{{
				Node:          bcm.Node{Hostname: f.hostname, UUID: nodeUUID},
				CloudSettings: &bcm.CloudSettings{InstanceID: instanceSelfLink},
			}},
			sysInfo: []bcm.SysInfoCollector{{
				UUID: nodeUUID,
				GPUs: []bcm.GPU{{SerialNumber: f.serial}},
			}},
		},
		listInstancesPage: func(context.Context, listInstancesPageArgs) (*listInstancesPageResult, error) {
			return &listInstancesPageResult{Instances: []*Instance{{
				ID:                 f.instanceID,
				Name:               f.instanceName,
				Zone:               zoneURL,
				PhysicalHost:       f.physicalHost,
				ReservationProject: f.topologyProject,
				Reservation:        f.reservation,
				Block:              f.block,
				Subblock:           f.subBlock,
			}}}, nil
		},
	}
}

func TestDiscoverGcpReservationSubBlocksIsTenantScoped(t *testing.T) {
	const (
		tenantA = "11111111-1111-1111-1111-111111111111"
		tenantB = "22222222-2222-2222-2222-222222222222"
	)

	pool := dbtest.NewMaestroTestDB(t)
	store := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(pool)
	kg := knowledge.New(pool)

	tenantAInitial := gcpTenantIsolationFixture{
		reservationProject: "reservation-project-a",
		reservation:        "shared-reservation",
		block:              "shared-block",
		subBlock:           "shared-subblock",
		hostCount:          1,
		topologyProject:    "topology-project-a",
		zone:               "us-east1-a",
		hostname:           "shared-host",
		instanceID:         1001,
		instanceName:       "instance-a",
		physicalHost:       "physical-host-a",
		serial:             "serial-a",
	}
	tenantBInitial := gcpTenantIsolationFixture{
		reservationProject: "reservation-project-b",
		reservation:        "shared-reservation",
		block:              "shared-block",
		subBlock:           "shared-subblock",
		hostCount:          2,
		topologyProject:    "topology-project-b",
		zone:               "us-west1-a",
		hostname:           "shared-host",
		instanceID:         2001,
		instanceName:       "instance-b",
		physicalHost:       "physical-host-b",
		serial:             "serial-b",
	}
	tenantAReplacement := gcpTenantIsolationFixture{
		reservationProject: "reservation-project-a",
		reservation:        "replacement-reservation",
		block:              "replacement-block",
		subBlock:           "replacement-subblock",
		hostCount:          3,
		topologyProject:    "topology-project-a",
		zone:               "us-east1-b",
		hostname:           "replacement-host",
		instanceID:         1002,
		instanceName:       "instance-a-replacement",
		physicalHost:       "physical-host-a-replacement",
		serial:             "serial-a-replacement",
	}

	if err := runGCPReservationSubBlockDiscovery(t, tenantAInitial.discoveryRun(tenantA, store, kg)); err != nil {
		t.Fatalf("tenant A discovery failed: %v", err)
	}
	if err := runGCPReservationSubBlockDiscovery(t, tenantBInitial.discoveryRun(tenantB, store, kg)); err != nil {
		t.Fatalf("tenant B discovery failed: %v", err)
	}

	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA)
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB)
	assertGCPTenantDiscoveryState(t, ctxA, tenantA, store, kg, tenantAInitial)
	assertGCPTenantDiscoveryState(t, ctxB, tenantB, store, kg, tenantBInitial)

	if err := runGCPReservationSubBlockDiscovery(t, tenantAReplacement.discoveryRun(tenantA, store, kg)); err != nil {
		t.Fatalf("tenant A replacement discovery failed: %v", err)
	}

	assertGCPTenantDiscoveryState(t, ctxA, tenantA, store, kg, tenantAReplacement)
	assertGCPTenantDiscoveryState(t, ctxB, tenantB, store, kg, tenantBInitial)
}

func assertGCPTenantDiscoveryState(
	t *testing.T,
	ctx context.Context,
	tenantUUID string,
	store cspdiscovereddomainsstore.CSPDiscoveredDomainsStore,
	kg knowledge.Graph,
	want gcpTenantIsolationFixture,
) {
	t.Helper()

	snapshot, err := store.GetLatestCSPDiscoveredDomainSnapshot(ctx, cspdiscovereddomainsstore.ProviderGCP)
	if err != nil {
		t.Fatalf("getting snapshot: %v", err)
	}
	if snapshot.TenantUUID.String() != tenantUUID || snapshot.AccountID != want.reservationProject {
		t.Fatalf("snapshot = %#v, want tenant %s project %q", snapshot, tenantUUID, want.reservationProject)
	}

	domains, err := store.GetActiveCSPDiscoveredDomains(ctx, cspdiscovereddomainsstore.ProviderGCP, cspdiscovereddomainsstore.ActiveDomainFilter{})
	if err != nil {
		t.Fatalf("getting active domains: %v", err)
	}
	if len(domains) != 1 {
		t.Fatalf("active domains = %#v, want one", domains)
	}
	domain := domains[0]
	wantResourceID := want.reservation + "/" + want.block + "/" + want.subBlock
	if domain.TenantUUID.String() != tenantUUID || domain.ResourceID != wantResourceID || domain.HostCount != int(want.hostCount) {
		t.Fatalf("active domain = %#v, want tenant %s resource %q host count %d", domain, tenantUUID, wantResourceID, want.hostCount)
	}

	facts := queryGCPKnowledgeFacts(t, ctx, kg, &knowledge.Query{System: knowledge.TopologySystemName})
	if len(facts) != 1 {
		t.Fatalf("current topology facts = %#v, want one", facts)
	}
	fact := facts[0]
	if fact.TenantUUID.String() != tenantUUID || fact.SystemKey != want.hostname {
		t.Fatalf("topology fact = %#v, want tenant %s hostname %q", fact, tenantUUID, want.hostname)
	}
	assertGCPKnowledgeProperty(t, fact.Properties, "tenant_id", want.topologyProject)
	assertGCPKnowledgeProperty(t, fact.Properties, "instance_id", strconv.FormatUint(want.instanceID, 10))
	assertGCPKnowledgeProperty(t, fact.Properties, "bcm_serial", want.serial)
}
