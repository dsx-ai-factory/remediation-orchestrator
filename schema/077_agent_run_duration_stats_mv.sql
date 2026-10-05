-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Materialized view for agent run duration statistics (p50, p90, p95 percentiles)
-- Used for dashboard line charts showing agent performance over time
-- Generates a continuous date series to fill gaps with zeros for consistent charting

DROP MATERIALIZED VIEW IF EXISTS agent_run_duration_stats CASCADE;
DROP MATERIALIZED VIEW IF EXISTS agent_run_duration_stats_overall CASCADE;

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
    SELECT EXTRACT(EPOCH FROM (completed_at - created_at)) / 60.0 AS duration_minutes
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND completed_at IS NOT NULL
) sub;

-- Unique index required for REFRESH MATERIALIZED VIEW CONCURRENTLY
CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_run_duration_stats_overall_id ON agent_run_duration_stats_overall (id);

-- Daily duration stats
CREATE MATERIALIZED VIEW agent_run_duration_stats AS
WITH date_bounds AS (
    -- Get the date range from agent_runs data
    SELECT
        date_trunc('day', MIN(created_at))::date AS min_date,
        date_trunc('day', CURRENT_TIMESTAMP)::date AS max_date
    FROM agent_runs
    WHERE indexed_by_version >= 1
      AND completed_at IS NOT NULL
),
all_days AS (
    -- Generate all days in the range
    SELECT generate_series(
        (SELECT min_date FROM date_bounds),
        (SELECT max_date FROM date_bounds),
        '1 day'::interval
    )::date AS day
),
daily_stats AS (
    -- Calculate actual stats for days with data
    SELECT
        date_trunc('day', created_at)::date AS day,
        AVG(duration_minutes)::numeric(10,2) AS mean_minutes,
        PERCENTILE_CONT(0.50) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p50_minutes,
        PERCENTILE_CONT(0.90) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p90_minutes,
        PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY duration_minutes)::numeric(10,2) AS p95_minutes,
        COUNT(*)::int AS run_count
    FROM (
        SELECT
            created_at,
            EXTRACT(EPOCH FROM (completed_at - created_at)) / 60.0 AS duration_minutes
        FROM agent_runs
        WHERE indexed_by_version >= 1
          AND completed_at IS NOT NULL
    ) sub
    GROUP BY date_trunc('day', created_at)::date
)
SELECT
    ad.day::timestamp AS day,
    COALESCE(ds.mean_minutes, 0)::numeric(10,2) AS mean_minutes,
    COALESCE(ds.p50_minutes, 0)::numeric(10,2) AS p50_minutes,
    COALESCE(ds.p90_minutes, 0)::numeric(10,2) AS p90_minutes,
    COALESCE(ds.p95_minutes, 0)::numeric(10,2) AS p95_minutes,
    COALESCE(ds.run_count, 0)::int AS run_count
FROM all_days ad
LEFT JOIN daily_stats ds ON ad.day = ds.day
ORDER BY ad.day;

-- Index for time-based queries
CREATE INDEX IF NOT EXISTS idx_agent_run_duration_stats_day ON agent_run_duration_stats (day);

-- Unique index required for REFRESH MATERIALIZED VIEW CONCURRENTLY
CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_run_duration_stats_day_unique ON agent_run_duration_stats (day);
