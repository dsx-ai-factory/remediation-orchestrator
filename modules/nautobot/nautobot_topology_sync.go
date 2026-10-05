// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nautobot

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/topology"
)

type (
	syncTopologyArgs struct{}
	// hostPlacement is a member's physical placement, which topology.Block
	// cannot carry.
	hostPlacement struct {
		Rack     string
		DataHall string
	}
	// topologySnapshot is one fetch's complete view. It never crosses the
	// activity boundary: at fleet scale the member list serialized in blocks
	// and again as placement keys approaches Temporal's payload warning.
	topologySnapshot struct {
		Topology            topology.Topology
		PlacementByHostname map[string]hostPlacement
	}
)

// syncTopology is a temporal activity registered in module initialization (see
// nautobot.go). Fetch and write are one activity so the snapshot stays in
// process; a write failure refetches on retry, which costs one cheap read.
func (p *topologyProvider) syncTopology(ctx context.Context, _ syncTopologyArgs) (*struct{}, error) {
	snap, err := p.fetchTopology(ctx)
	if err != nil {
		return nil, err
	}
	return p.writeTopologyToDB(ctx, *snap)
}

// scopedDomainIds resolves which NVLink domains belong to this deployment.
// Replacing the VLAN mechanism with a Nautobot tenant label is a change to
// this function alone.
func (p *topologyProvider) scopedDomainIds(ctx context.Context) ([]string, error) {
	result, err := p.activities.getInterfacesByVlan(ctx, getInterfacesByVlanArgs{Vlans: p.vlans})
	if err != nil {
		return nil, fmt.Errorf("failed to resolve domain scope for vlans %v: %w", p.vlans, err)
	}

	ids := make([]string, 0)
	seen := make(map[string]struct{})
	for _, iface := range result.Data.Interfaces {
		if iface.ConnectedInterface == nil {
			continue
		}
		// Devices outside any NVLink domain (CPU servers, for example) carry an
		// empty list and contribute no scope.
		for _, domain := range iface.ConnectedInterface.Device.NvlinkDomain {
			if domain.Id == "" {
				continue
			}
			if _, ok := seen[domain.Id]; ok {
				continue
			}
			seen[domain.Id] = struct{}{}
			ids = append(ids, domain.Id)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// fetchTopology only reads from Nautobot, so a failure here ends the sync
// before the write and leaves the previously synced rows in place.
func (p *topologyProvider) fetchTopology(ctx context.Context) (*topologySnapshot, error) {
	ids, err := p.scopedDomainIds(ctx)
	if err != nil {
		return nil, err
	}

	blocks := make([]*topology.Block, 0, len(ids))
	placementByHostname := make(map[string]hostPlacement)
	if len(ids) > 0 {
		// An unfiltered nvlink_domains query would return the whole site.
		result, err := p.activities.getNvlinkDomainsById(ctx, getNvlinkDomainsByIdArgs{Ids: ids})
		if err != nil {
			return nil, fmt.Errorf("failed to fetch nvlink domains: %w", err)
		}

		domains := result.Data.NvlinkDomains
		slices.SortFunc(domains, func(a, b NvlinkDomain) int {
			return strings.Compare(a.Name, b.Name)
		})

		for i, domain := range domains {
			hostnames := make([]string, 0, len(domain.Members))
			for _, member := range domain.Members {
				if _, ok := p.computeModels[member.DeviceType.Model]; !ok {
					continue
				}
				hostnames = append(hostnames, member.Name)
				if member.Rack.Name != "" || member.Location.Name != "" {
					placementByHostname[member.Name] = hostPlacement{
						Rack:     member.Rack.Name,
						DataHall: member.Location.Name,
					}
				}
			}
			blocks = append(blocks, newDomainBlock(i, domain.Name, hostnames))
		}
	}

	// Legitimate on a site with no NVLink hardware, but also what a
	// misconfiguration looks like.
	if len(blocks) == 0 {
		slog.WarnContext(ctx, "nautobot topology resolved to zero blocks",
			"vlans", p.vlans, "domainIds", len(ids))
	}

	return &topologySnapshot{
		Topology:            topology.Topology{Blocks: blocks},
		PlacementByHostname: placementByHostname,
	}, nil
}

// writeTopologyToDB replaces this tenant's blocks wholesale, so a domain
// Nautobot stopped listing stops answering lookups. Deterministic failures
// (missing pool, refused empty overwrite) are non-retryable: retrying cannot
// change the outcome, and the activity would otherwise burn its full
// schedule-to-close window.
func (p *topologyProvider) writeTopologyToDB(ctx context.Context, snap topologySnapshot) (*struct{}, error) {
	top := snap.Topology
	if p.pool == nil {
		return nil, temporal.NewNonRetryableApplicationError(
			errNoTopologyPool.Error(), "TopologyPoolNotConfigured", errNoTopologyPool)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	// An empty snapshot over a populated table is far more likely a transient
	// glitch (VLAN renumbering, half-applied Nautobot change) than a genuinely
	// emptied site, and overwriting would blind every read until the next good
	// sync. Fail instead; a real decommission clears the table manually.
	incoming := 0
	for _, block := range top.Blocks {
		incoming += len(block.Hostnames())
	}
	if incoming == 0 {
		var existing int
		if countErr := tx.QueryRow(ctx, `
			SELECT count(*)
			FROM nautobot_topology_nodes
			WHERE tenant_uuid = @tenant_uuid`,
			pgx.NamedArgs{"tenant_uuid": tenantUUID}).Scan(&existing); countErr != nil {
			return nil, fmt.Errorf("failed to count nautobot topology nodes: %w", countErr)
		}
		if existing > 0 {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("refusing to overwrite %d topology host rows with an empty fetch", existing),
				"EmptyTopologyOverwriteRefused", nil)
		}
	}

	_, err = tx.Exec(ctx, "DELETE FROM nautobot_topology_nodes WHERE tenant_uuid = @tenant_uuid", pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to delete nautobot topology blocks: %w", err)
	}

	seenDomains := make(map[string]bool, len(top.Blocks))
	domainNames := make([]string, 0, len(top.Blocks))
	for _, block := range top.Blocks {
		hostnames := block.Hostnames()
		racks := make([]string, len(hostnames))
		datahalls := make([]string, len(hostnames))
		for i, hostname := range hostnames {
			placement := snap.PlacementByHostname[hostname]
			racks[i] = placement.Rack
			datahalls[i] = placement.DataHall
		}

		_, err = tx.Exec(ctx, `
			INSERT INTO nautobot_topology_nodes (tenant_uuid, domain_name, hostname, rack, datahall)
			SELECT @tenant_uuid, @domain_name, h, r, d
			FROM unnest(@hostnames::text[], @racks::text[], @datahalls::text[]) AS t(h, r, d)
			ON CONFLICT (tenant_uuid, domain_name, hostname) DO NOTHING`, pgx.NamedArgs{
			"tenant_uuid": tenantUUID,
			"domain_name": block.Name,
			"hostnames":   hostnames,
			"racks":       racks,
			"datahalls":   datahalls,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to insert nautobot topology block %s: %w", block.Name, err)
		}

		if block.DomainName == "" {
			continue
		}
		if !seenDomains[block.DomainName] {
			seenDomains[block.DomainName] = true
			domainNames = append(domainNames, block.DomainName)
		}
	}

	// Presence-only upsert; state and metadata are operator-asserted via
	// setDomain. cluster_id is empty: a nautobot deployment has no cluster
	// identity, and the column is slated for deletion.
	if len(domainNames) > 0 {
		_, err = tx.Exec(ctx, `
			INSERT INTO domains (tenant_uuid, cluster_id, name, last_seen_at)
			SELECT @tenant_uuid, '', name, now()
			FROM unnest(@domains::text[]) AS t(name)
			ON CONFLICT (tenant_uuid, cluster_id, name) DO UPDATE SET last_seen_at = now()`,
			pgx.NamedArgs{
				"tenant_uuid": tenantUUID,
				"domains":     domainNames,
			})
		if err != nil {
			return nil, fmt.Errorf("failed to record nautobot topology domains: %w", err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return &struct{}{}, nil
}
