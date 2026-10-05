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
	"fmt"
	"net/url"
	"strconv"
	"strings"

	computepb "cloud.google.com/go/compute/apiv1/computepb"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/cspdiscovereddomainsstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/knowledge"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/bcm"
)

const (
	DiscoverGcpSubBlocksScheduleID   = "schedule_discover_gcp_reservation_sub_blocks"
	DiscoverGcpSubBlocksWorkflowName = "discover_gcp_reservation_sub_blocks"
)

type (
	insertGcpCSPDomainSnapshotArgs struct {
		Snapshot *cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot
	}

	upsertGcpCSPDiscoveredDomainsArgs struct {
		Provider cspdiscovereddomainsstore.Provider
		Domains  []*cspdiscovereddomainsstore.CSPDiscoveredDomain
	}
)

type listInstancesPageFunc func(context.Context, listInstancesPageArgs) (*listInstancesPageResult, error)

// gcpCSPDiscoveryActivities holds the store for GCP CSP domain discovery activities.
type gcpCSPDiscoveryActivities struct {
	store cspdiscovereddomainsstore.CSPDiscoveredDomainsStore
	// kg and bcmInventoryProvider are optional so topology capture can enrich
	// the existing discovery loop without making domain upserts depend on KG.
	kg                   knowledge.Graph
	bcmInventoryProvider bcm.InventoryProvider
	// listInstancesPage runs inside this activity so the scheduled workflow does
	// not persist fleet-sized instance pages in Temporal history.
	listInstancesPage listInstancesPageFunc
}

func (a *gcpCSPDiscoveryActivities) insertGcpCSPDomainSnapshot(ctx context.Context, args insertGcpCSPDomainSnapshotArgs) (*struct{}, error) {
	if err := a.store.InsertCSPDiscoveredDomainSnapshot(ctx, args.Snapshot); err != nil {
		return nil, fmt.Errorf("inserting CSP domain snapshot: %w", err)
	}
	return &struct{}{}, nil
}

func (a *gcpCSPDiscoveryActivities) upsertGcpCSPDiscoveredDomains(ctx context.Context, args upsertGcpCSPDiscoveredDomainsArgs) (*struct{}, error) {
	if err := a.store.UpsertCSPDiscoveredDomains(ctx, args.Provider, args.Domains); err != nil {
		return nil, fmt.Errorf("upserting CSP discovered domains: %w", err)
	}
	if a.kg != nil && a.bcmInventoryProvider != nil && a.listInstancesPage != nil {
		records, err := a.instanceTopologyRecords(ctx)
		if err != nil {
			activity.GetLogger(ctx).Warn("failed to build GCP topology records", "error", err)
			return &struct{}{}, nil
		}
		if _, err := knowledge.InsertTopologyRecords(ctx, a.kg, records); err != nil {
			activity.GetLogger(ctx).Warn("failed to insert GCP topology records", "error", err)
		}
	}
	return &struct{}{}, nil
}

// isGcpSubBlockAvailable returns true when a sub-block has capacity, no instances
// currently using it, and at least one healthy host matching the semantics in
// domain_discovery_report.template.star's _gcp_domain_discovery_report.
func isGcpSubBlockAvailable(sb *ReservationSubBlockInfo) bool {
	if sb == nil {
		return false
	}
	return sb.Count > 0 && sb.InUseCount == 0 && sb.HealthyHostCount > 0
}

func gcpSubBlockToDiscoveredDomain(sb *ReservationSubBlockInfo) *cspdiscovereddomainsstore.CSPDiscoveredDomain {
	if sb == nil {
		return nil
	}
	healthStatus := cspdiscovereddomainsstore.DomainHealthStatusUnhealthy
	if sb.HealthStatus == computepb.ReservationSubBlockHealthInfo_HEALTHY.String() {
		healthStatus = cspdiscovereddomainsstore.DomainHealthStatusHealthy
	}

	return &cspdiscovereddomainsstore.CSPDiscoveredDomain{
		Provider:     cspdiscovereddomainsstore.ProviderGCP,
		ResourceID:   fmt.Sprintf("%s/%s/%s", sb.Reservation, sb.Block, sb.Name),
		HostCount:    int(sb.HealthyHostCount),
		InUseCount:   int(sb.InUseCount),
		HealthStatus: healthStatus,
		Metadata: map[string]any{
			"reservation":        sb.Reservation,
			"block":              sb.Block,
			"subblock":           sb.Name,
			"scheduling_type":    sb.SchedulingType,
			"health_status":      sb.HealthStatus,
			"healthy_host_count": sb.HealthyHostCount,
		},
	}
}

// instanceTopologyRecords joins GCP instance data with BCM host inventory.
// GCP has reservation hierarchy and host IDs; BCM has hostnames and GPU serials,
// so this is where the topology fact becomes hostname-shaped.
func (a *gcpCSPDiscoveryActivities) instanceTopologyRecords(ctx context.Context) ([]*knowledge.TopologyRecord, error) {
	nodes, err := a.bcmInventoryProvider.FetchNodesWithCloudSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetching BCM nodes with cloud settings: %w", err)
	}

	wantedSelfLinks := make(map[string]struct{}, len(nodes))
	for _, node := range nodes {
		if node.CloudSettings == nil {
			continue
		}
		if selfLink := strings.TrimSpace(node.CloudSettings.InstanceID); selfLink != "" {
			wantedSelfLinks[selfLink] = struct{}{}
		}
	}
	if len(wantedSelfLinks) == 0 {
		return nil, nil
	}

	instancesBySelfLink, err := a.fetchTopologyInstancesBySelfLink(ctx, wantedSelfLinks)
	if err != nil {
		return nil, err
	}

	uuids := make([]string, 0, len(nodes))
	for _, node := range nodes {
		if node.CloudSettings == nil || strings.TrimSpace(node.UUID) == "" {
			continue
		}
		if _, ok := instancesBySelfLink[strings.TrimSpace(node.CloudSettings.InstanceID)]; ok {
			uuids = append(uuids, node.UUID)
		}
	}

	var sysInfo []bcm.SysInfoCollector
	if len(uuids) > 0 {
		sysInfo, err = a.bcmInventoryProvider.FetchSysInfo(ctx, uuids)
		if err != nil {
			return nil, fmt.Errorf("fetching BCM sysinfo: %w", err)
		}
	}
	return gcpInstancesToTopologyRecords(instancesBySelfLink, nodes, sysInfo), nil
}

// fetchTopologyInstancesBySelfLink pages GCP instances inside the upsert
// activity so large fleets do not get copied through workflow history.
func (a *gcpCSPDiscoveryActivities) fetchTopologyInstancesBySelfLink(ctx context.Context, wantedSelfLinks map[string]struct{}) (map[string]*Instance, error) {
	instancesBySelfLink := make(map[string]*Instance, len(wantedSelfLinks))
	pageToken := ""
	for {
		page, err := a.listInstancesPage(ctx, listInstancesPageArgs{PageToken: pageToken})
		if err != nil {
			return nil, fmt.Errorf("listing GCP instances page: %w", err)
		}
		if page == nil {
			return nil, fmt.Errorf("listing GCP instances page: empty result")
		}
		for selfLink, instance := range gcpInstancesBySelfLink(page.Instances) {
			if _, ok := wantedSelfLinks[selfLink]; ok {
				instancesBySelfLink[selfLink] = instance
			}
		}
		if page.NextPageToken == "" {
			return instancesBySelfLink, nil
		}
		pageToken = page.NextPageToken
	}
}

// gcpInstancesToTopologyRecords keeps the GCP/BCM join as a pure data
// transformation. The activity wrapper owns the RPC calls.
func gcpInstancesToTopologyRecords(
	instancesBySelfLink map[string]*Instance,
	nodes []bcm.NodeWithCloudSettings,
	sysInfo []bcm.SysInfoCollector,
) []*knowledge.TopologyRecord {
	sysInfoByUUID := make(map[string]bcm.SysInfoCollector, len(sysInfo))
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
		bcmInstanceID := strings.TrimSpace(node.CloudSettings.InstanceID)
		instance, ok := instancesBySelfLink[bcmInstanceID]
		if !ok {
			continue
		}

		props := []knowledge.Property{
			{Type: "csp", Value: string(cspdiscovereddomainsstore.ProviderGCP)},
			{Type: "zone", Value: instance.Zone},
			{Type: "tenant_id", Value: instance.ReservationProject},
			{Type: "capacity_reservation_id", Value: instance.Reservation},
			{Type: "capacity_block_id", Value: instance.Block},
			{Type: "capacity_subblock_id", Value: instance.Subblock},
			{Type: "host_id", Value: instance.PhysicalHost},
			{Type: "instance_id", Value: strconv.FormatUint(instance.ID, 10)},
			{Type: "instance_name", Value: instance.Name},
			{Type: "reservation_affinity", Value: instance.ReservationAffinity},
			{Type: "bcm_instance_id", Value: bcmInstanceID},
		}
		if collector, ok := sysInfoByUUID[node.UUID]; ok {
			props = bcm.AppendSysInfoTopologyProperties(props, collector)
		}
		records = append(records, &knowledge.TopologyRecord{
			Hostname:   hostname,
			Properties: props,
		})
	}
	return records
}

// gcpInstancesBySelfLink indexes instances by the same relative self-link value
// stored in BCM cloud settings.
func gcpInstancesBySelfLink(instances []*Instance) map[string]*Instance {
	out := make(map[string]*Instance, len(instances))
	for _, instance := range instances {
		if instance == nil {
			continue
		}
		if selfLink := gcpTopologyInstanceSelfLink(instance); selfLink != "" {
			out[selfLink] = instance
		}
	}
	return out
}

// gcpTopologyInstanceSelfLink builds the same relative instance key BCM stores
// in cloud settings: projects/<project>/zones/<zone>/instances/<numeric-id>.
func gcpTopologyInstanceSelfLink(instance *Instance) string {
	if instance == nil || strings.TrimSpace(instance.Zone) == "" || instance.ID == 0 {
		return ""
	}
	zoneRelPath := gcpTopologyZonePath(instance.Zone)
	if zoneRelPath == "" {
		return ""
	}
	return fmt.Sprintf("%s/instances/%d", zoneRelPath, instance.ID)
}

// gcpTopologyZonePath accepts the raw GCP zone field from the instance payload,
// which may be a full resource URL or an already-relative projects/... path.
func gcpTopologyZonePath(zone string) string {
	zone = strings.TrimSpace(zone)
	if zone == "" {
		return ""
	}
	if parsed, err := url.Parse(zone); err == nil && parsed.Path != "" {
		zone = parsed.Path
	}
	parts := strings.Split(strings.Trim(zone, "/"), "/")
	for i, part := range parts {
		if part == "projects" {
			return strings.Join(parts[i:], "/")
		}
	}
	return ""
}

func (sm *Module) discoverGcpReservationSubBlocks(ctx workflow.Context) error {
	l := workflow.GetLogger(ctx)
	l.Info("starting GCP reservation sub-block discovery")

	reservationProject, err := sm.getReservationProject(ctx)
	if err != nil {
		return temporal.NewNonRetryableApplicationError("getting reservation project", "ConfigError", err)
	}

	subBlocks, err := sm.listAllReservationSubBlocks(ctx, reservationProject)
	if err != nil {
		return fmt.Errorf("listing reservation sub-blocks: %w", err)
	}

	discoveredDomains := make([]*cspdiscovereddomainsstore.CSPDiscoveredDomain, 0, len(subBlocks))
	availableDomainCount := 0
	inUseDomainCount := 0

	for _, sb := range subBlocks {
		if isGcpSubBlockAvailable(sb) {
			availableDomainCount++
		} else if sb.InUseCount > 0 {
			inUseDomainCount++
		}
		discoveredDomains = append(discoveredDomains, gcpSubBlockToDiscoveredDomain(sb))
	}

	snapshot := &cspdiscovereddomainsstore.CSPDiscoveredDomainSnapshot{
		Provider:         cspdiscovereddomainsstore.ProviderGCP,
		AccountID:        reservationProject,
		TotalDomains:     len(discoveredDomains),
		AvailableDomains: availableDomainCount,
		InUseDomains:     inUseDomainCount,
	}

	if _, err := sm.insertGcpCSPDomainSnapshotFn(ctx, insertGcpCSPDomainSnapshotArgs{Snapshot: snapshot}).Get(ctx); err != nil {
		return fmt.Errorf("inserting CSP domain snapshot: %w", err)
	}

	if _, err := sm.upsertGcpCSPDiscoveredDomainsFn(ctx, upsertGcpCSPDiscoveredDomainsArgs{
		Provider: cspdiscovereddomainsstore.ProviderGCP,
		Domains:  discoveredDomains,
	}).Get(ctx); err != nil {
		return fmt.Errorf("upserting CSP discovered domains: %w", err)
	}

	l.Info("completed GCP reservation sub-block discovery",
		"reservation_project", snapshot.AccountID,
		"total_sub_blocks", snapshot.TotalDomains,
		"available_sub_blocks", snapshot.AvailableDomains,
		"in_use_sub_blocks", snapshot.InUseDomains,
	)

	return nil
}
