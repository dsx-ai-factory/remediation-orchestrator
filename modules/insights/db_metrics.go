// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type (
	countNVLDomainsInputArgs  struct{}
	countNVLDomainsOutputArgs struct {
		MinHostsPerDomain int64
		TotalDomains      int64
		AvailableDomains  int64
		PartialDomains    int64
		DomainSize        int64
	}
)

// Materialize domain counts once so every threshold shares the same facts and
// avoids repeating the knowledgegraph scan and aggregation.
const countNVLDomainsQuery = `
WITH params AS (
    SELECT
        @max_hosts_per_domain::int AS max_hosts_per_domain,
        @tenant_uuid::uuid AS tenant_uuid,
        now() AS ts
),

facts_at AS (
    SELECT
        p.ts,
        kf.fact_id,
        hostname_prop.prop_value AS hostname
    FROM params p
    JOIN knowledgegraph_facts kf
        ON kf.valid_at @> p.ts
    JOIN knowledgegraph_properties hostname_prop
        ON hostname_prop.fact_id = kf.fact_id
        AND hostname_prop.prop_type = 'hostname'
    WHERE kf.system = 'slurm'
        AND kf.tenant_uuid = p.tenant_uuid
        AND hostname_prop.prop_value LIKE @hostname_like
),

-- Each state and reservation value is matched on its own, so anchored patterns
-- apply to every value rather than to a joined string.
host_avail AS (
    SELECT
        fa.ts,
        split_part(trim(fa.hostname), @group_delimiter, @group_part) AS nvl_domain,
        fa.hostname,
        NOT COALESCE(bool_or(
            (kp.prop_type = 'state' AND @unavailable_state_pattern <> '' AND kp.prop_value ~* @unavailable_state_pattern)
            OR (kp.prop_type = 'reservation' AND @unavailable_reservation_pattern <> '' AND kp.prop_value ~* @unavailable_reservation_pattern)
        ), FALSE) AS avail
    FROM facts_at fa
    JOIN knowledgegraph_properties kp
        ON kp.fact_id = fa.fact_id
        AND kp.prop_type IN ('reservation','state')
    GROUP BY fa.ts, fa.fact_id, fa.hostname
),

domain_counts AS MATERIALIZED (
    SELECT
        ha.ts,
        ha.nvl_domain,
        COUNT(DISTINCT ha.hostname) AS existing_nodes,
        COUNT(DISTINCT ha.hostname) FILTER (WHERE ha.avail) AS available_nodes
    FROM host_avail ha
    GROUP BY ha.ts, ha.nvl_domain
)

SELECT
    thresholds.min_hosts_per_domain,
    COUNT(*) FILTER (WHERE dc.existing_nodes >= thresholds.min_hosts_per_domain)::bigint
        AS total_domains,
    COUNT(*) FILTER (WHERE dc.available_nodes >= thresholds.min_hosts_per_domain)::bigint
        AS available_domains,
    COUNT(*) FILTER (WHERE dc.existing_nodes < thresholds.min_hosts_per_domain)::bigint
        AS partial_domains
FROM domain_counts dc
CROSS JOIN params p
CROSS JOIN LATERAL generate_series(0, p.max_hosts_per_domain) AS thresholds(min_hosts_per_domain)
GROUP BY thresholds.min_hosts_per_domain
ORDER BY thresholds.min_hosts_per_domain;
`

func (mod *Module) activityCountNVLDomains(ctx context.Context, _ countNVLDomainsInputArgs) (*countNVLDomainsOutputArgs, error) {
	if mod.cfg == nil {
		// mod.logger.Debug("config not available, skipping NVL domains metric")
		return &countNVLDomainsOutputArgs{}, nil
	}
	if mod.cfg.NVLHostsPerDomain <= 0 {
		// mod.logger.Debug("nvl_hosts_per_domain not configured, skipping NVL domains metric")
		return &countNVLDomainsOutputArgs{}, nil
	}
	if mod.cfg.NVLGPUPerHost <= 0 {
		// mod.logger.Debug("nvl_gpu_per_host not configured, skipping NVL domains metric")
		return &countNVLDomainsOutputArgs{}, nil
	}
	if mod.cfg.DomainPolicy.GroupDelimiter == "" {
		// Without a delimiter every hostname is its own domain and every complete-domain count reads 0.
		mod.logger.Error("domain_policy.group_delimiter is not configured, skipping NVL domains metric")
		return &countNVLDomainsOutputArgs{}, nil
	}

	if mod.pool == nil {
		// mod.logger.Warn("database pool not available for insights module, skipping NVL domains metric")
		return &countNVLDomainsOutputArgs{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	rows, err := mod.pool.Query(ctx, countNVLDomainsQuery, pgx.NamedArgs{
		"max_hosts_per_domain":            mod.cfg.NVLHostsPerDomain,
		"tenant_uuid":                     tenantUUID,
		"hostname_like":                   mod.cfg.DomainPolicy.HostnameLike,
		"group_delimiter":                 mod.cfg.DomainPolicy.GroupDelimiter,
		"group_part":                      mod.cfg.DomainPolicy.GroupPart,
		"unavailable_state_pattern":       mod.cfg.DomainPolicy.UnavailableStatePattern,
		"unavailable_reservation_pattern": mod.cfg.DomainPolicy.UnavailableReservationPattern,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to query NVL domains: %w", err)
	}
	results, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[countNVLDomainsOutputArgs])
	if err != nil {
		return nil, fmt.Errorf("failed to collect NVL domains: %w", err)
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("failed to query NVL domains: %w", pgx.ErrNoRows)
	}

	for i := range results {
		result := &results[i]
		result.DomainSize = result.MinHostsPerDomain * int64(mod.cfg.NVLGPUPerHost)
		if mod.metricsModule != nil {
			mod.metricsModule.SetIntGauge(ctx, metrics.SetIntGaugeArgs{
				GaugeName:  MetricNVLDomains,
				GaugeValue: result.AvailableDomains,
				AttributeValues: map[string]string{
					"domain_size": fmt.Sprintf("%d", result.DomainSize),
					"node_count":  fmt.Sprintf("%d", result.MinHostsPerDomain),
				},
			})
		}
	}

	// The query orders thresholds so the activity still returns the configured maximum.
	result := results[len(results)-1]
	return &result, nil
}
