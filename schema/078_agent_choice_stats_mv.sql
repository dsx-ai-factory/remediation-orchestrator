-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Materialized view for agent choice distribution
-- Used for dashboard pie charts showing outcome distribution

DROP MATERIALIZED VIEW IF EXISTS agent_final_choice_stats CASCADE;
DROP MATERIALIZED VIEW IF EXISTS agent_choice_stats CASCADE;

CREATE MATERIALIZED VIEW agent_choice_stats AS
SELECT
    COALESCE(final_choice, 'UNKNOWN') AS choice,
    COUNT(*)::int AS total_count,
    -- Get the description from the most recent run that has this choice defined
    (
        SELECT choices->>COALESCE(final_choice, 'UNKNOWN')
        FROM agent_runs ar2
        WHERE ar2.indexed_by_version >= 1
          AND ar2.choices ? COALESCE(agent_runs.final_choice, 'UNKNOWN')
        ORDER BY ar2.started_at DESC
        LIMIT 1
    ) AS description
FROM agent_runs
WHERE indexed_by_version >= 1
GROUP BY final_choice
ORDER BY total_count DESC;

-- Index for lookups
CREATE INDEX IF NOT EXISTS idx_agent_choice_stats_choice ON agent_choice_stats (choice);

-- Unique index required for REFRESH MATERIALIZED VIEW CONCURRENTLY
CREATE UNIQUE INDEX IF NOT EXISTS idx_agent_choice_stats_choice_unique ON agent_choice_stats (choice);