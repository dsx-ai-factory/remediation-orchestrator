// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package bcm

import (
	"context"
	"fmt"
	"testing"

	"github.com/oracle/oci-go-sdk/v65/core"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/oci/ocicompute"
)

type ociGpuMemoryFabricDiscoveryTestRun struct {
	tenantUUID        string
	nodes             []OCICloudNode
	gmcResults        map[string]*getOciGpuMemoryClusterResult
	fabrics           []*ocicompute.OciGpuMemoryFabricSummary
	hostsMap          map[string][]*ocicompute.OciComputeHost
	tenancyOCID       string
	store             cspdiscovereddomainsstore.CSPDiscoveredDomainsStore
	kg                knowledge.Graph
	inventoryProvider InventoryProvider
	insertErr         error
	upsertErr         error
	getAllErr         error
}

type ociGpuMemoryFabricDiscoveryTestResult struct {
	snapshot                    *cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot
	domains                     []*cspdiscovereddomainsstore.CSPDiscoveredDomain
	fabricIDsByGpuMemoryCluster map[string]string
}

func runOciGpuMemoryFabricDiscovery(t *testing.T, run ociGpuMemoryFabricDiscoveryTestRun) (ociGpuMemoryFabricDiscoveryTestResult, error) {
	t.Helper()

	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	result := ociGpuMemoryFabricDiscoveryTestResult{}
	activities := &ociCSPDiscoveryActivities{
		store:             run.store,
		kg:                run.kg,
		inventoryProvider: run.inventoryProvider,
	}

	getOciNodes := func(_ context.Context, _ getOciNodesArgs) (*getOciNodesResult, error) {
		if run.getAllErr != nil {
			return nil, run.getAllErr
		}
		return &getOciNodesResult{Nodes: run.nodes}, nil
	}
	getOciGpuMemoryCluster := func(_ context.Context, args getOciGpuMemoryClusterArgs) (*getOciGpuMemoryClusterResult, error) {
		if gmc, ok := run.gmcResults[args.GpuMemoryCluster]; ok {
			return gmc, nil
		}
		return nil, fmt.Errorf("unexpected GMC lookup: %s", args.GpuMemoryCluster)
	}
	insertSnapshot := func(ctx context.Context, args insertOciCSPDomainSnapshotArgs) (*struct{}, error) {
		if run.insertErr != nil {
			return nil, run.insertErr
		}
		result.snapshot = args.Snapshot
		return activities.insertOciCSPDomainSnapshot(ctx, args)
	}
	upsertDomains := func(ctx context.Context, args upsertOciCSPDiscoveredDomainsArgs) (*struct{}, error) {
		if run.upsertErr != nil {
			return nil, run.upsertErr
		}
		result.domains = args.Domains
		result.fabricIDsByGpuMemoryCluster = args.GpuMemoryClusterFabricIDs
		return activities.upsertOciCSPDiscoveredDomains(ctx, args)
	}

	env.RegisterActivityWithOptions(getOciNodes, activity.RegisterOptions{Name: "bcm/test_discover_get_oci_nodes"})
	env.RegisterActivityWithOptions(getOciGpuMemoryCluster, activity.RegisterOptions{Name: "bcm/test_discover_get_oci_gmc"})
	env.RegisterActivityWithOptions(insertSnapshot, activity.RegisterOptions{Name: "bcm/test_discover_insert_snapshot"})
	env.RegisterActivityWithOptions(upsertDomains, activity.RegisterOptions{Name: "bcm/test_discover_upsert_domains"})

	m := &Module{}
	m.getOciNodesFn = temporalutil.NewExecuteActivityFunc("bcm", "test_discover_get_oci_nodes", getOciNodes, temporalutil.DefaultFastTimeout)
	m.getOciGpuMemoryClusterFn = temporalutil.NewExecuteActivityFunc("bcm", "test_discover_get_oci_gmc", getOciGpuMemoryCluster, temporalutil.DefaultFastTimeout)
	m.insertOciCSPDomainSnapshotFn = temporalutil.NewExecuteActivityFunc("bcm", "test_discover_insert_snapshot", insertSnapshot, temporalutil.DefaultFastTimeout)
	m.upsertOciCSPDiscoveredDomainsFn = temporalutil.NewExecuteActivityFunc("bcm", "test_discover_upsert_domains", upsertDomains, temporalutil.DefaultFastTimeout)
	m.ociComputeModule = &mockOciComputeModule{
		tenancyOCID: run.tenancyOCID,
		listFabrics: func() ([]*ocicompute.OciGpuMemoryFabricSummary, error) {
			return run.fabrics, nil
		},
		listHosts: func(fabricOCID string) ([]*ocicompute.OciComputeHost, error) {
			return run.hostsMap[fabricOCID], nil
		},
	}

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		if run.tenantUUID != "" {
			ctx = tenantcontext.WithTenantUUID(ctx, run.tenantUUID)
		}
		return m.discoverOciGpuMemoryFabrics(ctx)
	})
	if !env.IsWorkflowCompleted() {
		t.Fatal("workflow did not complete")
	}
	return result, env.GetWorkflowError()
}

type bcmTenantIsolationFixture struct {
	tenancyOCID   string
	resourceID    string
	compartmentID string
	gmcID         string
	providerID    string
	hostname      string
	instanceID    string
	serial        string
}

func (f bcmTenantIsolationFixture) discoveryRun(
	tenantUUID string,
	store cspdiscovereddomainsstore.CSPDiscoveredDomainsStore,
	kg knowledge.Graph,
) ociGpuMemoryFabricDiscoveryTestRun {
	nodeUUID := "node-" + f.serial
	return ociGpuMemoryFabricDiscoveryTestRun{
		tenantUUID: tenantUUID,
		nodes: []OCICloudNode{{
			CloudSettings: &OCISettings{GpuMemoryCluster: f.gmcID, Provider: f.providerID},
		}},
		gmcResults: map[string]*getOciGpuMemoryClusterResult{
			f.gmcID: {Cluster: &OCIGPUMemoryCluster{GpuMemoryFabricID: f.resourceID}},
		},
		fabrics: []*ocicompute.OciGpuMemoryFabricSummary{{
			Fabric: &core.ComputeGpuMemoryFabricSummary{
				Id:             strPtr(f.resourceID),
				CompartmentId:  strPtr(f.compartmentID),
				FabricHealth:   core.ComputeGpuMemoryFabricFabricHealthHealthy,
				LifecycleState: core.ComputeGpuMemoryFabricLifecycleStateAvailable,
			},
		}},
		hostsMap: map[string][]*ocicompute.OciComputeHost{
			// This test is about tenant isolation, so keep the host healthy and let
			// the fabric discover as real capacity.
			f.resourceID: {{
				LifecycleState: string(core.ComputeHostLifecycleStateOccupied),
				Health:         string(core.ComputeHostHealthHealthy),
			}},
		},
		tenancyOCID: f.tenancyOCID,
		store:       store,
		kg:          kg,
		inventoryProvider: testInventoryProvider{
			nodes: []NodeWithCloudSettings{{
				Node: Node{Hostname: f.hostname, UUID: nodeUUID},
				CloudSettings: &CloudSettings{
					CompartmentID:    f.compartmentID,
					InstanceID:       f.instanceID,
					GpuMemoryCluster: f.gmcID,
					Provider:         f.providerID,
				},
			}},
			sysInfo: []SysInfoCollector{{
				UUID: nodeUUID,
				GPUs: []GPU{{SerialNumber: f.serial}},
			}},
		},
	}
}

func TestDiscoverOciGpuMemoryFabricsIsTenantScoped(t *testing.T) {
	const (
		tenantA = "11111111-1111-1111-1111-111111111111"
		tenantB = "22222222-2222-2222-2222-222222222222"
	)

	pool := dbtest.NewMaestroTestDB(t)
	store := cspdiscovereddomainsstore.NewPgxCSPDiscoveredDomainsStore(pool)
	kg := knowledge.New(pool)

	tenantAInitial := bcmTenantIsolationFixture{
		tenancyOCID:   "tenancy-a",
		resourceID:    "shared-fabric",
		compartmentID: "compartment-a",
		gmcID:         "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
		providerID:    "dddddddd-dddd-dddd-dddd-dddddddddddd",
		hostname:      "shared-host",
		instanceID:    "instance-a",
		serial:        "serial-a",
	}
	tenantBInitial := bcmTenantIsolationFixture{
		tenancyOCID:   "tenancy-b",
		resourceID:    "shared-fabric",
		compartmentID: "compartment-b",
		gmcID:         "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
		providerID:    "eeeeeeee-eeee-eeee-eeee-eeeeeeeeeeee",
		hostname:      "shared-host",
		instanceID:    "instance-b",
		serial:        "serial-b",
	}
	tenantAReplacement := bcmTenantIsolationFixture{
		tenancyOCID:   "tenancy-a",
		resourceID:    "replacement-fabric",
		compartmentID: "compartment-a-replacement",
		gmcID:         "cccccccc-cccc-cccc-cccc-cccccccccccc",
		providerID:    "dddddddd-dddd-dddd-dddd-dddddddddddd",
		hostname:      "replacement-host",
		instanceID:    "instance-a-replacement",
		serial:        "serial-a-replacement",
	}

	if _, err := runOciGpuMemoryFabricDiscovery(t, tenantAInitial.discoveryRun(tenantA, store, kg)); err != nil {
		t.Fatalf("tenant A discovery failed: %v", err)
	}
	if _, err := runOciGpuMemoryFabricDiscovery(t, tenantBInitial.discoveryRun(tenantB, store, kg)); err != nil {
		t.Fatalf("tenant B discovery failed: %v", err)
	}

	ctxA := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantA)
	ctxB := tenantcontext.WithTenantUUIDInContext(t.Context(), tenantB)
	assertBCMTenantDiscoveryState(t, ctxA, tenantA, store, kg, tenantAInitial)
	assertBCMTenantDiscoveryState(t, ctxB, tenantB, store, kg, tenantBInitial)

	if _, err := runOciGpuMemoryFabricDiscovery(t, tenantAReplacement.discoveryRun(tenantA, store, kg)); err != nil {
		t.Fatalf("tenant A replacement discovery failed: %v", err)
	}

	assertBCMTenantDiscoveryState(t, ctxA, tenantA, store, kg, tenantAReplacement)
	assertBCMTenantDiscoveryState(t, ctxB, tenantB, store, kg, tenantBInitial)
}

func assertBCMTenantDiscoveryState(
	t *testing.T,
	ctx context.Context,
	tenantUUID string,
	store cspdiscovereddomainsstore.CSPDiscoveredDomainsStore,
	kg knowledge.Graph,
	want bcmTenantIsolationFixture,
) {
	t.Helper()

	snapshot, err := store.GetLatestCSPDiscoveredDomainSnapshot(ctx, cspdiscovereddomainsstore.ProviderOCI)
	if err != nil {
		t.Fatalf("getting snapshot: %v", err)
	}
	if snapshot.TenantUUID.String() != tenantUUID || snapshot.AccountID != want.tenancyOCID {
		t.Fatalf("snapshot = %#v, want tenant %s tenancy %q", snapshot, tenantUUID, want.tenancyOCID)
	}

	domains, err := store.GetActiveCSPDiscoveredDomains(ctx, cspdiscovereddomainsstore.ProviderOCI, cspdiscovereddomainsstore.ActiveDomainFilter{})
	if err != nil {
		t.Fatalf("getting active domains: %v", err)
	}
	if len(domains) != 1 {
		t.Fatalf("active domains = %#v, want one", domains)
	}
	domain := domains[0]
	if domain.TenantUUID.String() != tenantUUID || domain.ResourceID != want.resourceID || domain.Metadata["compartment_id"] != want.compartmentID {
		t.Fatalf("active domain = %#v, want tenant %s resource %q compartment %q", domain, tenantUUID, want.resourceID, want.compartmentID)
	}

	facts := queryOCIKnowledgeFacts(t, ctx, kg, &knowledge.Query{System: knowledge.TopologySystemName})
	if len(facts) != 1 {
		t.Fatalf("current topology facts = %#v, want one", facts)
	}
	fact := facts[0]
	if fact.TenantUUID.String() != tenantUUID || fact.SystemKey != want.hostname {
		t.Fatalf("topology fact = %#v, want tenant %s hostname %q", fact, tenantUUID, want.hostname)
	}
	assertOCIKnowledgeProperty(t, fact.Properties, "provider_id", want.providerID)
	assertOCIKnowledgeProperty(t, fact.Properties, "instance_id", want.instanceID)
	assertOCIKnowledgeProperty(t, fact.Properties, "bcm_serial", want.serial)
}
