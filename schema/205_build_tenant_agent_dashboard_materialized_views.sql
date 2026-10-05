-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Defer population until the swap migration so the staging views cannot become
-- stale between committed migration versions.

CREATE MATERIALIZED VIEW agent_tool_path_stats_new AS
WITH tool_sequences AS (
    SELECT
        r.tenant_uuid,
        r.id AS agent_run_pk,
        r.created_at AS ds,
        r.final_choice,
        r.tools AS run_tools,
        STRING_AGG(tc.tool_name, ' -> ' ORDER BY tc.sequence_id) AS tool_path
    FROM agent_runs r
    JOIN agent_tool_calls tc ON tc.agent_run_id = r.id
    WHERE r.indexed_by_version >= 1
    GROUP BY r.tenant_uuid, r.id, r.created_at, r.final_choice, r.tools
),
tool_docs AS (
    SELECT DISTINCT
        tenant_uuid,
        tool_path,
        jsonb_object_agg(tool_elem->>'name', tool_elem->>'description') AS tool_descriptions
    FROM tool_sequences,
         LATERAL jsonb_array_elements(run_tools) AS tool_elem
    WHERE tool_elem->>'name' IS NOT NULL
    GROUP BY tenant_uuid, tool_path
)
SELECT
    sub.day,
    sub.tool_path,
    SUM(sub.choice_count)::int AS total_count,
    jsonb_object_agg(
        COALESCE(sub.final_choice, 'UNKNOWN'),
        sub.choice_count
    ) AS choice_counts,
    COALESCE(td.tool_descriptions, '{}'::jsonb) AS tool_descriptions,
    sub.tenant_uuid
FROM (
    SELECT
        tenant_uuid,
        date_trunc('day', ds) AS day,
        tool_path,
        final_choice,
        COUNT(*)::int AS choice_count
    FROM tool_sequences
    GROUP BY 1, 2, 3, 4
) sub
LEFT JOIN tool_docs td
    ON td.tenant_uuid = sub.tenant_uuid
   AND td.tool_path = sub.tool_path
GROUP BY sub.tenant_uuid, sub.day, sub.tool_path, td.tool_descriptions
WITH NO DATA;

CREATE UNIQUE INDEX idx_agent_tool_path_stats_unique_new
    ON agent_tool_path_stats_new (tenant_uuid, day, tool_path);
CREATE INDEX idx_agent_tool_path_stats_day_new
    ON agent_tool_path_stats_new (tenant_uuid, day DESC);
CREATE INDEX idx_agent_tool_path_stats_total_new
    ON agent_tool_path_stats_new (tenant_uuid, total_count DESC);
CREATE INDEX idx_agent_tool_path_stats_choices_new
    ON agent_tool_path_stats_new USING GIN (choice_counts);

CREATE MATERIALIZED VIEW agent_run_duration_stats_overall_new AS
SELECT
    1 AS id,
    AVG(duration_minutes)::numeric(10,2) AS mean_minutes,
    PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p50_minutes,
    PERCENTILE_CONT(0.90) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p90_minutes,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p95_minutes,
    COUNT(*)::int AS total_runs,
    tenant_uuid
FROM (
    SELECT
        tenant_uuid,
        EXTRACT(EPOCH FROM (completed_at - started_at)) / 60.0 AS duration_minutes
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND completed_at IS NOT NULL
      AND completed_at > started_at
) sub
GROUP BY tenant_uuid
WITH NO DATA;

CREATE UNIQUE INDEX idx_agent_run_duration_stats_overall_tenant_new
    ON agent_run_duration_stats_overall_new (tenant_uuid);

CREATE MATERIALIZED VIEW agent_run_duration_stats_hourly_new AS
SELECT
    date_trunc('hour', started_at) AS bucket,
    AVG(duration_minutes)::numeric(10,2) AS mean_minutes,
    PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p50_minutes,
    PERCENTILE_CONT(0.90) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p90_minutes,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p95_minutes,
    COUNT(*)::int AS run_count,
    tenant_uuid
FROM (
    SELECT
        tenant_uuid,
        started_at,
        EXTRACT(EPOCH FROM (completed_at - started_at)) / 60.0 AS duration_minutes
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND completed_at IS NOT NULL
      AND completed_at > started_at
) sub
GROUP BY tenant_uuid, date_trunc('hour', started_at)
ORDER BY tenant_uuid, bucket
WITH NO DATA;

CREATE UNIQUE INDEX idx_agent_run_duration_stats_hourly_tenant_bucket_new
    ON agent_run_duration_stats_hourly_new (tenant_uuid, bucket);

CREATE MATERIALIZED VIEW agent_choice_stats_hourly_new AS
WITH hourly_counts AS (
    SELECT
        tenant_uuid,
        date_trunc('hour', started_at) AS bucket,
        COALESCE(final_choice, 'UNKNOWN') AS choice,
        COUNT(*)::int AS count
    FROM agent_runs
    WHERE indexed_by_version >= 1
    GROUP BY tenant_uuid, date_trunc('hour', started_at), COALESCE(final_choice, 'UNKNOWN')
),
choice_descriptions AS (
    SELECT DISTINCT ON (tenant_uuid, COALESCE(final_choice, 'UNKNOWN'))
        tenant_uuid,
        COALESCE(final_choice, 'UNKNOWN') AS choice,
        choices->>COALESCE(final_choice, 'UNKNOWN') AS description
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND choices ? COALESCE(final_choice, 'UNKNOWN')
    ORDER BY tenant_uuid, COALESCE(final_choice, 'UNKNOWN'), started_at DESC
)
SELECT
    hc.bucket,
    hc.choice,
    hc.count,
    cd.description,
    hc.tenant_uuid
FROM hourly_counts hc
LEFT JOIN choice_descriptions cd
    ON cd.tenant_uuid = hc.tenant_uuid
   AND cd.choice = hc.choice
ORDER BY hc.tenant_uuid, hc.bucket, hc.choice
WITH NO DATA;

CREATE INDEX idx_agent_choice_stats_hourly_choice_new
    ON agent_choice_stats_hourly_new (tenant_uuid, choice);
CREATE UNIQUE INDEX idx_agent_choice_stats_hourly_unique_new
    ON agent_choice_stats_hourly_new (tenant_uuid, bucket, choice);

---- create above / drop below ----

DROP MATERIALIZED VIEW agent_tool_path_stats_new;
DROP MATERIALIZED VIEW agent_run_duration_stats_overall_new;
DROP MATERIALIZED VIEW agent_run_duration_stats_hourly_new;
DROP MATERIALIZED VIEW agent_choice_stats_hourly_new;
