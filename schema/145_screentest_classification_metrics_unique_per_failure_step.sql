-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Failure classification: partial UNIQUE constraint on per-failure metric rows. Backs the ON CONFLICT
-- DO NOTHING in WriteAgentClassificationMetrics so that a Temporal activity
-- retry after a worker crash cannot produce duplicate rows that would inflate
-- per-summary cost rollups (the same rollups that future budget enforcement
-- on agent_classification reads).
--
-- The partial predicate WHERE failure_id IS NOT NULL excludes run-level
-- agent_recommendation rows (which legally have NULL failure_id per
-- migration 120's CHECK). Run-level uniqueness is enforced separately via
-- screentest_run_analyses.summary_id UNIQUE.
--
-- CONCURRENTLY is intentionally NOT used. screentest_classification_metrics
-- is added by migration 120 and has zero rows in production today: the
-- per-failure agent path is dormant (registered but not yet dispatched),
-- and the run-level path is not implemented. A non-concurrent CREATE on an
-- empty table is instant and takes only a brief SHARE lock; switching to
-- CONCURRENTLY would require pulling the statement out of the migration's
-- transaction wrapper, which the project's migration framework does not
-- support without bespoke handling.
CREATE UNIQUE INDEX IF NOT EXISTS uniq_screentest_classification_metrics_per_failure_step
    ON screentest_classification_metrics(failure_id, step)
    WHERE failure_id IS NOT NULL;

---- create above / drop below ----

DROP INDEX IF EXISTS uniq_screentest_classification_metrics_per_failure_step;
