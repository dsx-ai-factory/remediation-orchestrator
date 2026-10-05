-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Materialized view for agent tool path statistics
-- This aggregates tool paths with dynamic counts per final_choice stored as JSONB
-- No hardcoded status or choice values - all buckets are computed from the data
-- Includes tool_descriptions JSONB mapping tool names to their docstrings

CREATE MATERIALIZED VIEW IF NOT EXISTS agent_tool_path_stats AS
WITH tool_sequences AS (
    SELECT
        r.id AS agent_run_pk,
        r.created_at AS ds,
        r.final_choice,
        r.tools AS run_tools,
        STRING_AGG(tc.tool_name, ' -> ' ORDER BY tc.sequence_id) AS tool_path
    FROM agent_runs r
    JOIN agent_tool_calls tc ON tc.agent_run_id = r.id
    WHERE r.indexed_by_version >= 1
    GROUP BY r.id, r.created_at, r.final_choice, r.tools
),
-- Extract tool name -> description mappings from the tools JSONB array
tool_docs AS (
    SELECT DISTINCT
        tool_path,
        jsonb_object_agg(tool_elem->>'name', tool_elem->>'description') AS tool_descriptions
    FROM tool_sequences,
         LATERAL jsonb_array_elements(run_tools) AS tool_elem
    WHERE tool_elem->>'name' IS NOT NULL
    GROUP BY tool_path
)
SELECT
    sub.day,
    sub.tool_path,
    SUM(sub.choice_count)::int AS total_count,
    jsonb_object_agg(
        COALESCE(sub.final_choice, 'UNKNOWN'),
        sub.choice_count
    ) AS choice_counts,
    COALESCE(td.tool_descriptions, '{}'::jsonb) AS tool_descriptions
FROM (
    SELECT
        date_trunc('day', ds) AS day,
        tool_path,
        final_choice,
        COUNT(*)::int AS choice_count
    FROM tool_sequences
    GROUP BY 1, 2, 3
) sub
LEFT JOIN tool_docs td ON td.tool_path = sub.tool_path
GROUP BY sub.day, sub.tool_path, td.tool_descriptions;

-- Create unique index to support REFRESH MATERIALIZED VIEW CONCURRENTLY
CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_tool_path_stats_unique 
    ON agent_tool_path_stats (day, tool_path);

-- Index for efficient filtering by day
CREATE INDEX IF NOT EXISTS idx_agent_tool_path_stats_day 
    ON agent_tool_path_stats (day DESC);

-- Index for sorting by total_count (common query pattern)
CREATE INDEX IF NOT EXISTS idx_agent_tool_path_stats_total 
    ON agent_tool_path_stats (total_count DESC);

-- GIN index for JSONB queries on choice_counts
CREATE INDEX IF NOT EXISTS idx_agent_tool_path_stats_choices 
    ON agent_tool_path_stats USING GIN (choice_counts);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_agent_tool_path_stats_choices;
DROP INDEX IF EXISTS idx_agent_tool_path_stats_total;
DROP INDEX IF EXISTS idx_agent_tool_path_stats_day;
DROP INDEX IF EXISTS idx_agent_tool_path_stats_unique;
DROP MATERIALIZED VIEW IF EXISTS agent_tool_path_stats;
