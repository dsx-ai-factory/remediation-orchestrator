// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package cspdiscovereddomainsstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantcontext"
)

// PgxCSPDiscoveredDomainsStore implements CSPDiscoveredDomainsStore against PostgreSQL.
type PgxCSPDiscoveredDomainsStore struct {
	pool *pgxpool.Pool
}

// NewPgxCSPDiscoveredDomainsStore creates a PgxCSPDiscoveredDomainsStore backed by the given connection pool.
func NewPgxCSPDiscoveredDomainsStore(pool *pgxpool.Pool) *PgxCSPDiscoveredDomainsStore {
	return &PgxCSPDiscoveredDomainsStore{pool: pool}
}

func (p *PgxCSPDiscoveredDomainsStore) GetActiveCSPDiscoveredDomains(ctx context.Context, provider Provider, filter ActiveDomainFilter) ([]*CSPDiscoveredDomain, error) {
	if !provider.isValidProvider() {
		return nil, fmt.Errorf("invalid provider %q", provider)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := p.pool.Query(ctx, `
		SELECT tenant_uuid, id, provider, resource_id, host_count, in_use_count, health_status, metadata, first_seen_at, last_seen_at, disappeared_at
		FROM csp_discovered_domains
		WHERE tenant_uuid = @tenantUUID
		  AND provider = @provider
		  AND disappeared_at IS NULL
		  AND (@availableOnly = false OR (host_count > 0 AND in_use_count = 0))
		ORDER BY first_seen_at ASC, resource_id ASC`,
		pgx.NamedArgs{"tenantUUID": tenantUUID, "provider": provider, "availableOnly": filter.AvailableOnly})
	if err != nil {
		return nil, fmt.Errorf("failed to query active CSP discovered domains: %w", err)
	}

	result, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[CSPDiscoveredDomain])
	if err != nil {
		return nil, fmt.Errorf("failed to collect active CSP discovered domains: %w", err)
	}
	return result, nil
}

func (p *PgxCSPDiscoveredDomainsStore) GetLatestCSPDiscoveredDomainSnapshot(ctx context.Context, provider Provider) (*CSPDiscoveredDomainSnapshot, error) {
	if !provider.isValidProvider() {
		return nil, fmt.Errorf("invalid provider %q", provider)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := p.pool.Query(ctx, `
		SELECT tenant_uuid, id, provider, account_id, snapshot_time, total_domains, available_domains, in_use_domains
		FROM csp_discovered_domain_snapshots
		WHERE tenant_uuid = @tenantUUID
		  AND provider = @provider
		ORDER BY snapshot_time DESC
		LIMIT 1`,
		pgx.NamedArgs{"tenantUUID": tenantUUID, "provider": provider})
	if err != nil {
		return nil, fmt.Errorf("failed to query latest CSP discovered domain snapshot: %w", err)
	}

	s, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[CSPDiscoveredDomainSnapshot])
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrCSPDiscoveredDomainNotFound
		}
		return nil, fmt.Errorf("failed to get latest CSP discovered domain snapshot: %w", err)
	}
	return &s, nil
}

func (p *PgxCSPDiscoveredDomainsStore) InsertCSPDiscoveredDomainSnapshot(ctx context.Context, snapshot *CSPDiscoveredDomainSnapshot) error {
	if err := validateCSPDiscoveredDomainSnapshot(snapshot); err != nil {
		return err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO csp_discovered_domain_snapshots
		    (tenant_uuid, provider, account_id, snapshot_time, total_domains, available_domains, in_use_domains)
		VALUES (@tenantUUID, @provider, @accountID, NOW(), @totalDomains, @availableDomains, @inUseDomains)`,
		pgx.NamedArgs{
			"tenantUUID":       tenantUUID,
			"provider":         snapshot.Provider,
			"accountID":        snapshot.AccountID,
			"totalDomains":     snapshot.TotalDomains,
			"availableDomains": snapshot.AvailableDomains,
			"inUseDomains":     snapshot.InUseDomains,
		})
	if err != nil {
		return fmt.Errorf("failed to insert CSP discovered domain snapshot: %w", err)
	}
	return nil
}

// UpsertCSPDiscoveredDomains writes the full current set for a provider in one round trip.
// Domains present for the tenant and provider but absent from the batch are tombstoned.
// An empty batch tombstones all active domains for the tenant and provider.
// All domains in the slice must share the given Provider.
func (p *PgxCSPDiscoveredDomainsStore) UpsertCSPDiscoveredDomains(ctx context.Context, provider Provider, domains []*CSPDiscoveredDomain) error {
	if !provider.isValidProvider() {
		return fmt.Errorf("invalid provider %q", provider)
	}
	if err := validateCSPDiscoveredDomains(provider, domains); err != nil {
		return err
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	type domainBatch struct {
		resourceIDs    []string
		hostCounts     []int
		inUseCounts    []int
		healthStatuses []string
		metadatas      [][]byte
	}
	batch := domainBatch{
		resourceIDs:    make([]string, len(domains)),
		hostCounts:     make([]int, len(domains)),
		inUseCounts:    make([]int, len(domains)),
		healthStatuses: make([]string, len(domains)),
		metadatas:      make([][]byte, len(domains)),
	}
	for i, d := range domains {
		batch.resourceIDs[i] = d.ResourceID
		batch.hostCounts[i] = d.HostCount
		batch.inUseCounts[i] = d.InUseCount
		batch.healthStatuses[i] = string(d.HealthStatus)
		if d.Metadata == nil {
			batch.metadatas[i] = []byte("{}")
		} else {
			b, err := json.Marshal(d.Metadata)
			if err != nil {
				return fmt.Errorf("failed to marshal metadata for resource %s: %w", d.ResourceID, err)
			}
			batch.metadatas[i] = b
		}
	}

	_, err := p.pool.Exec(ctx, `
		WITH current AS (
		    SELECT *
		    FROM unnest(
		        @resourceIDs::text[],
		        @hostCounts::int[],
		        @inUseCounts::int[],
		        @healthStatuses::csp_discovered_domain_health_status[],
		        @metadatas::jsonb[]
		    ) AS t(resource_id, host_count, in_use_count, health_status, metadata)
		),
		upserted AS (
		    INSERT INTO csp_discovered_domains
		        (tenant_uuid, provider, resource_id, host_count, in_use_count, health_status, metadata, first_seen_at, last_seen_at, disappeared_at)
		    SELECT @tenantUUID, @provider, resource_id, host_count, in_use_count, health_status, metadata, NOW(), NOW(), NULL
		    FROM current
		    ON CONFLICT (tenant_uuid, provider, resource_id) DO UPDATE SET
		        last_seen_at   = NOW(),
		        host_count     = EXCLUDED.host_count,
		        in_use_count   = EXCLUDED.in_use_count,
		        health_status  = EXCLUDED.health_status,
		        metadata       = EXCLUDED.metadata,
		        disappeared_at = NULL
		)
		UPDATE csp_discovered_domains
		SET disappeared_at = NOW()
		WHERE tenant_uuid = @tenantUUID
		  AND provider = @provider
		  AND disappeared_at IS NULL
		  AND resource_id NOT IN (SELECT resource_id FROM current)`,
		pgx.NamedArgs{
			"tenantUUID":     tenantUUID,
			"provider":       provider,
			"resourceIDs":    batch.resourceIDs,
			"hostCounts":     batch.hostCounts,
			"inUseCounts":    batch.inUseCounts,
			"healthStatuses": batch.healthStatuses,
			"metadatas":      batch.metadatas,
		})
	if err != nil {
		return fmt.Errorf("failed to upsert CSP discovered domains: %w", err)
	}
	return nil
}
