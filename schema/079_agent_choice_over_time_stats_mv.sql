-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Materialized view for agent final choice counts over time
-- Used for dashboard stacked bar charts showing choice distribution per day

DROP MATERIALIZED VIEW IF EXISTS agent_choice_over_time_stats CASCADE;

CREATE MATERIALIZED VIEW agent_choice_over_time_stats AS
WITH date_bounds AS (
    SELECT
        date_trunc('day', MIN(created_at))::date AS min_date,
        date_trunc('day', CURRENT_TIMESTAMP)::date AS max_date
    FROM agent_runs
    WHERE indexed_by_version >= 1
),
all_days AS (
    SELECT generate_series(
        (SELECT min_date FROM date_bounds),
        (SELECT max_date FROM date_bounds),
        '1 day'::interval
    )::date AS day
),
all_choices AS (
    SELECT DISTINCT COALESCE(final_choice, 'UNKNOWN') AS final_choice
    FROM agent_runs
    WHERE indexed_by_version >= 1
),
day_choice_pairs AS (
    SELECT ad.day, ac.final_choice
    FROM all_days ad
    CROSS JOIN all_choices ac
),
daily_counts AS (
    SELECT
        date_trunc('day', created_at)::date AS day,
        COALESCE(final_choice, 'UNKNOWN') AS final_choice,
        COUNT(*)::int AS count
    FROM agent_runs
    WHERE indexed_by_version >= 1
    GROUP BY date_trunc('day', created_at)::date, final_choice
)
SELECT
    dcp.day::timestamp AS day,
    dcp.final_choice,
    COALESCE(dc.count, 0)::int AS count
FROM day_choice_pairs dcp
LEFT JOIN daily_counts dc ON dcp.day = dc.day AND dcp.final_choice = dc.final_choice
ORDER BY dcp.day, dcp.final_choice;

-- Index for time-based queries
CREATE INDEX IF NOT EXISTS idx_agent_choice_over_time_stats_day ON agent_choice_over_time_stats (day);

-- Index for choice lookups
CREATE INDEX IF NOT EXISTS idx_agent_choice_over_time_stats_choice ON agent_choice_over_time_stats (final_choice);

-- Unique index required for REFRESH MATERIALIZED VIEW CONCURRENTLY
CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_choice_over_time_stats_unique ON agent_choice_over_time_stats (day, final_choice);
