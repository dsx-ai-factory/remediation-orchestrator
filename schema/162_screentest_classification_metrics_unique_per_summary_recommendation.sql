-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Partial UNIQUE on run-level metric rows (failure_id NULL), the sibling of
-- migration 145's per-failure index. Backs the ON CONFLICT DO NOTHING in
-- WriteRunRecommendationMetrics so a Temporal activity retry after a worker
-- crash cannot write a duplicate run-level metric row that would inflate the
-- per-summary cost rollups (SUM(tokens_input + tokens_output), AVG(duration_ms)).
--
-- 145's index excludes these rows (its predicate is WHERE failure_id IS NOT
-- NULL); run-level rows need their own uniqueness key. step is part of the key
-- so a summary can carry one agent_recommendation row and (legally per
-- migration 120's CHECK) one workflow-level agent_classification row without
-- colliding.
--
-- CONCURRENTLY is intentionally NOT used: the table is empty in production (the
-- agent path is dormant) and the migration framework wraps statements in a
-- transaction, so a non-concurrent CREATE on an empty table is instant.
CREATE UNIQUE INDEX IF NOT EXISTS uniq_screentest_classification_metrics_per_summary_step_runlevel
    ON screentest_classification_metrics(summary_id, step)
    WHERE failure_id IS NULL;

---- create above / drop below ----

DROP INDEX IF EXISTS uniq_screentest_classification_metrics_per_summary_step_runlevel;
