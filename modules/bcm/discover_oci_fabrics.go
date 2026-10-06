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
	"strings"

	ocicore "github.com/oracle/oci-go-sdk/v65/core"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
)

const (
	DiscoverOciGpuMemoryFabricsScheduleID   = "schedule_discover_oci_gpu_memory_fabrics"
	DiscoverOciGpuMemoryFabricsWorkflowName = "discover_oci_gpu_memory_fabrics"
)

type (
	insertOciCSPDomainSnapshotArgs struct {
		Snapshot *cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot
	}

	upsertOciCSPDiscoveredDomainsArgs struct {
		Provider                  cspdiscovereddomainsstore.Provider
		Domains                   []*cspdiscovereddomainsstore.CSPDiscoveredDomain
		GpuMemoryClusterFabricIDs map[string]string
	}
)

// ociCSPDiscoveryActivities holds the store for OCI CSP domain discovery activities.
type ociCSPDiscoveryActivities struct {
	store cspdiscovereddomainsstore.CSPDiscoveredDomainsStore
	// kg and inventoryProvider are optional so topology capture can piggyback on
	// the existing discovery loop without changing the domain upsert contract.
	kg                knowledge.Graph
	inventoryProvider InventoryProvider
}

func (a *ociCSPDiscoveryActivities) insertOciCSPDomainSnapshot(ctx context.Context, args insertOciCSPDomainSnapshotArgs) (*struct{}, error) {
	if err := a.store.InsertCSPDiscoveredDomainSnapshot(ctx, args.Snapshot); err != nil {
		return nil, fmt.Errorf("inserting CSP domain snapshot: %w", err)
	}
	return &struct{}{}, nil
}

func (a *ociCSPDiscoveryActivities) upsertOciCSPDiscoveredDomains(ctx context.Context, args upsertOciCSPDiscoveredDomainsArgs) (*struct{}, error) {
	if err := a.store.UpsertCSPDiscoveredDomains(ctx, args.Provider, args.Domains); err != nil {
		return nil, fmt.Errorf("upserting CSP discovered domains: %w", err)
	}
	if a.kg != nil && a.inventoryProvider != nil {
		records, err := a.gpuMemoryFabricTopologyRecords(ctx, args.GpuMemoryClusterFabricIDs)
		if err != nil {
			activity.GetLogger(ctx).Warn("failed to build OCI topology records", "error", err)
			return &struct{}{}, nil
		}
		if _, err := knowledge.InsertTopologyRecords(ctx, a.kg, records); err != nil {
			activity.GetLogger(ctx).Warn("failed to insert OCI topology records", "error", err)
		}
	}
	return &struct{}{}, nil
}

// gpuMemoryFabricTopologyRecords joins the existing OCI GMC-to-fabric map with
// BCM node data. OCI has fabric membership, while BCM has hostname, instance
// ID, and GPU serials, so this is where the topology fact becomes host-shaped.
func (a *ociCSPDiscoveryActivities) gpuMemoryFabricTopologyRecords(ctx context.Context, fabricIDsByGpuMemoryCluster map[string]string) ([]*knowledge.TopologyRecord, error) {
	if len(fabricIDsByGpuMemoryCluster) == 0 {
		return nil, nil
	}
	nodes, err := a.inventoryProvider.FetchNodesWithCloudSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetching BCM nodes with cloud settings: %w", err)
	}
	uuids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if node.CloudSettings == nil || strings.TrimSpace(node.Hostname) == "" || strings.TrimSpace(node.UUID) == "" {
			continue
		}
		if _, ok := fabricIDsByGpuMemoryCluster[strings.TrimSpace(node.CloudSettings.GpuMemoryCluster)]; ok {
			uuids = append(uuids, node.UUID)
		}
	}
	var sysInfo []SysInfoCollector
	if len(uuids) > 0 {
		var err error
		sysInfo, err = a.inventoryProvider.FetchSysInfo(ctx, uuids)
		if err != nil {
			return nil, fmt.Errorf("fetching BCM sysinfo: %w", err)
		}
	}
	return gpuMemoryFabricTopologyRecordsFromMap(fabricIDsByGpuMemoryCluster, nodes, sysInfo), nil
}

// gpuMemoryFabricTopologyRecordsFromMap creates hostname-keyed topology records
// from already-fetched OCI and BCM data. Keeping this small avoids pushing
// blended OCI/BCM concepts into the knowledge graph layer.
func gpuMemoryFabricTopologyRecordsFromMap(
	fabricIDsByGpuMemoryCluster map[string]string,
	nodes []NodeWithCloudSettings,
	sysInfo []SysInfoCollector,
) []*knowledge.TopologyRecord {
	sysInfoByUUID := make(map[string]SysInfoCollector, len(sysInfo))
	for _, collector := range sysInfo {
		if collector.UUID != "" {
			sysInfoByUUID[collector.UUID] = collector
		}
	}

	var records []*knowledge.TopologyRecord
	for _, node := range nodes {
		if node.CloudSettings == nil {
			continue
		}
		hostname := strings.TrimSpace(node.Hostname)
		if hostname == "" {
			continue
		}
		settings := node.CloudSettings
		gmc := strings.TrimSpace(settings.GpuMemoryCluster)
		fabricID, ok := fabricIDsByGpuMemoryCluster[gmc]
		if gmc == "" || !ok {
			continue
		}
		// Keep the properties close to the raw fields returned by OCI and BCM.
		// Consumers can blend records later using hostname, instance ID, GMC, or fabric ID.
		props := []knowledge.Property{
			{Type: "csp", Value: string(cspdiscovereddomainsstore.ProviderOCI)},
			{Type: "compartment_id", Value: settings.CompartmentID},
			{Type: "instance_id", Value: settings.InstanceID},
			{Type: "gpu_memory_cluster", Value: gmc},
			{Type: "provider_id", Value: settings.Provider},
			{Type: "fabric_id", Value: fabricID},
		}

		if collector, ok := sysInfoByUUID[node.UUID]; ok {
			props = AppendSysInfoTopologyProperties(props, collector)
		}
		records = append(records, &knowledge.TopologyRecord{
			Hostname:   hostname,
			Properties: props,
		})
	}
	return records
}

// A fabric is ready when it is healthy and in the AVAILABLE lifecycle state.
func isOciFabricReady(ociFabricStatus *ociFabricRegistrationStatus) bool {
	if ociFabricStatus == nil {
		return false
	}
	return ociFabricStatus.FabricHealth == string(ocicore.ComputeGpuMemoryFabricFabricHealthHealthy) &&
		ociFabricStatus.LifecycleState == string(ocicore.ComputeGpuMemoryFabricLifecycleStateAvailable)
}

func isOciFabricAvailable(ociFabricStatus *ociFabricRegistrationStatus) bool {
	return isOciFabricReady(ociFabricStatus) && ociFabricStatus.HealthyHostCount > 0
}

func ociFabricStatusToDiscoveredDomain(ociFabricStatus *ociFabricRegistrationStatus) *cspdiscovereddomainsstore.CSPDiscoveredDomain {
	if ociFabricStatus == nil {
		return nil
	}
	healthStatus := cspdiscovereddomainsstore.DomainHealthStatusUnhealthy
	if isOciFabricReady(ociFabricStatus) {
		healthStatus = cspdiscovereddomainsstore.DomainHealthStatusHealthy
	}

	inUseCount := 0
	if ociFabricStatus.IsRegistered {
		inUseCount = ociFabricStatus.HostStateCounts[string(ocicore.ComputeHostLifecycleStateOccupied)]
	}

	metadata := map[string]any{
		"fabric_health":      ociFabricStatus.FabricHealth,
		"lifecycle_state":    ociFabricStatus.LifecycleState,
		"host_state_counts":  ociFabricStatus.HostStateCounts,
		"host_health_counts": ociFabricStatus.HostHealthCounts,
	}
	if ociFabricStatus.CompartmentID != "" {
		metadata["compartment_id"] = ociFabricStatus.CompartmentID
	}

	return &cspdiscovereddomainsstore.CSPDiscoveredDomain{
		Provider:     cspdiscovereddomainsstore.ProviderOCI,
		ResourceID:   ociFabricStatus.FabricID,
		HostCount:    ociFabricStatus.HealthyHostCount,
		InUseCount:   inUseCount,
		HealthStatus: healthStatus,
		Metadata:     metadata,
	}
}

func (m *Module) discoverOciGpuMemoryFabrics(ctx workflow.Context) error {
	l := workflow.GetLogger(ctx)
	l.Info("starting OCI GPU memory fabric discovery")

	ociFabricStatuses, fabricIDsByGpuMemoryCluster, err := m.listOciGpuMemoryFabricRegistrationStatusesWithFabricMap(ctx)
	if err != nil {
		return fmt.Errorf("listing OCI GPU memory fabric registration statuses: %w", err)
	}

	discoveredDomains := make([]*cspdiscovereddomainsstore.CSPDiscoveredDomain, 0, len(ociFabricStatuses))
	availableDomainCount := 0
	inUseDomainCount := 0

	for _, ociFabricStatus := range ociFabricStatuses {
		if ociFabricStatus.IsRegistered {
			inUseDomainCount++
		} else if isOciFabricAvailable(ociFabricStatus) {
			availableDomainCount++
		}
		discoveredDomains = append(discoveredDomains, ociFabricStatusToDiscoveredDomain(ociFabricStatus))
	}

	tenancyOCID, err := m.ociComputeModule.TenancyOCID(ctx)
	if err != nil {
		return fmt.Errorf("getting tenancy OCID: %w", err)
	}

	snapshot := &cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot{
		Provider:         cspdiscovereddomainsstore.ProviderOCI,
		AccountID:        tenancyOCID,
		TotalDomains:     len(discoveredDomains),
		AvailableDomains: availableDomainCount,
		InUseDomains:     inUseDomainCount,
	}

	if _, err := m.insertOciCSPDomainSnapshotFn(ctx, insertOciCSPDomainSnapshotArgs{Snapshot: snapshot}).Get(ctx); err != nil {
		return fmt.Errorf("inserting CSP domain snapshot: %w", err)
	}

	if _, err := m.upsertOciCSPDiscoveredDomainsFn(ctx, upsertOciCSPDiscoveredDomainsArgs{
		Provider:                  cspdiscovereddomainsstore.ProviderOCI,
		Domains:                   discoveredDomains,
		GpuMemoryClusterFabricIDs: fabricIDsByGpuMemoryCluster,
	}).Get(ctx); err != nil {
		return fmt.Errorf("upserting CSP discovered domains: %w", err)
	}

	l.Info("completed OCI GPU memory fabric discovery",
		"tenancy_ocid", snapshot.AccountID,
		"total_fabrics", snapshot.TotalDomains,
		"available_fabrics", snapshot.AvailableDomains,
		"in_use_fabrics", snapshot.InUseDomains,
	)

	return nil
}
