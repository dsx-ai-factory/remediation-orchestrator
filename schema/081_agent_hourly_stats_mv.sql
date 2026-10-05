-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Replace daily/all-time materialized views with hourly-bucketed versions
-- Hourly granularity allows flexible query-time aggregation (hourly, daily, weekly, etc.)
-- Also fixes bug: uses started_at instead of created_at for duration calculations

-- Drop old MVs (from migrations 077, 078, 079)
DROP MATERIALIZED VIEW IF EXISTS agent_run_duration_stats CASCADE;
DROP MATERIALIZED VIEW IF EXISTS agent_run_duration_stats_overall CASCADE;
DROP MATERIALIZED VIEW IF EXISTS agent_choice_over_time_stats CASCADE;
DROP MATERIALIZED VIEW IF EXISTS agent_choice_stats CASCADE;

-- Drop new MVs so this migration is idempotent
DROP MATERIALIZED VIEW IF EXISTS agent_run_duration_stats_hourly CASCADE;
DROP MATERIALIZED VIEW IF EXISTS agent_choice_stats_hourly CASCADE;

-- Overall duration stats across all agent runs (for header badges)
CREATE MATERIALIZED VIEW agent_run_duration_stats_overall AS
SELECT
    1 AS id, -- Constant for unique index (single-row MV)
    AVG(duration_minutes)::numeric(10,2) AS mean_minutes,
    PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p50_minutes,
    PERCENTILE_CONT(0.90) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p90_minutes,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p95_minutes,
    COUNT(*)::int AS total_runs
FROM (
    SELECT EXTRACT(EPOCH FROM (completed_at - started_at)) / 60.0 AS duration_minutes
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND completed_at IS NOT NULL
      AND completed_at > started_at
) sub;

CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_run_duration_stats_overall_id ON agent_run_duration_stats_overall (id);

-- Hourly duration stats (no gap-filling; aggregation to day/week/month done at query time)
CREATE MATERIALIZED VIEW agent_run_duration_stats_hourly AS
SELECT
    date_trunc('hour', started_at) AS bucket,
    AVG(duration_minutes)::numeric(10,2) AS mean_minutes,
    PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p50_minutes,
    PERCENTILE_CONT(0.90) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p90_minutes,
    PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p95_minutes,
    COUNT(*)::int AS run_count
FROM (
    SELECT
        started_at,
        EXTRACT(EPOCH FROM (completed_at - started_at)) / 60.0 AS duration_minutes
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND completed_at IS NOT NULL
      AND completed_at > started_at
) sub
GROUP BY date_trunc('hour', started_at)
ORDER BY bucket;

CREATE INDEX IF NOT EXISTS idx_agent_run_duration_stats_hourly_bucket ON agent_run_duration_stats_hourly (bucket);

-- Unique index required for REFRESH MATERIALIZED VIEW CONCURRENTLY
CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_run_duration_stats_hourly_bucket_unique ON agent_run_duration_stats_hourly (bucket);

-- Hourly choice stats (unified: serves both pie chart and bar chart)
-- Includes description from most recent agent run for each choice
CREATE MATERIALIZED VIEW agent_choice_stats_hourly AS
WITH hourly_counts AS (
    SELECT
        date_trunc('hour', started_at) AS bucket,
        COALESCE(final_choice, 'UNKNOWN') AS choice,
        COUNT(*)::int AS count
    FROM agent_runs
    WHERE indexed_by_version >= 1
    GROUP BY date_trunc('hour', started_at), COALESCE(final_choice, 'UNKNOWN')
),
choice_descriptions AS (
    SELECT DISTINCT ON (COALESCE(final_choice, 'UNKNOWN'))
        COALESCE(final_choice, 'UNKNOWN') AS choice,
        choices->>COALESCE(final_choice, 'UNKNOWN') AS description
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND choices ? COALESCE(final_choice, 'UNKNOWN')
    ORDER BY COALESCE(final_choice, 'UNKNOWN'), started_at DESC
)
SELECT
    hc.bucket,
    hc.choice,
    hc.count,
    cd.description
FROM hourly_counts hc
LEFT JOIN choice_descriptions cd ON cd.choice = hc.choice
ORDER BY hc.bucket, hc.choice;

CREATE INDEX IF NOT EXISTS idx_agent_choice_stats_hourly_bucket ON agent_choice_stats_hourly (bucket);
CREATE INDEX IF NOT EXISTS idx_agent_choice_stats_hourly_choice ON agent_choice_stats_hourly (choice);

-- Unique index required for REFRESH MATERIALIZED VIEW CONCURRENTLY
CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_choice_stats_hourly_unique ON agent_choice_stats_hourly (bucket, choice);
