-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Metric records from v2 screentest results.
-- Metrics are stored per-test (hostname NULL) or per-host (hostname set).
-- Linked to both summary (for fast per-run queries) and result (for per-test queries).
CREATE TABLE IF NOT EXISTS screentest_run_result_metrics (
    id             BIGSERIAL PRIMARY KEY,
    summary_id     BIGINT NOT NULL REFERENCES screentest_run_summaries(id) ON DELETE CASCADE,
    result_id      BIGINT NOT NULL REFERENCES screentest_run_results(id) ON DELETE CASCADE,
    hostname       TEXT,                   -- NULL = test-level; set = per-host metric
    metric_name    TEXT NOT NULL CHECK (metric_name <> ''),
    value_text     TEXT NOT NULL,          -- canonical string representation
    value_numeric  DOUBLE PRECISION,       -- number metrics + booleans as 0.0/1.0; NULL for strings
    value_type     TEXT NOT NULL CHECK (value_type IN ('number', 'boolean', 'string')),
    unit           CITEXT,                 -- NULL = dimensionless metric; case-insensitive
    threshold_min  DOUBLE PRECISION,       -- normalized lower bound; NULL if no criteria
    threshold_max  DOUBLE PRECISION,       -- normalized upper bound; NULL if no criteria
    value_delta    DOUBLE PRECISION,       -- signed delta from expected; NULL if not provided
    passed         BOOLEAN,                -- NULL = no pass criteria defined; true/false = criteria evaluated
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Fast per-run report: all metrics for a test run
CREATE INDEX IF NOT EXISTS idx_screentest_run_result_metrics_summary_id
    ON screentest_run_result_metrics(summary_id);

-- Fast per-test queries: metrics linked to a specific named test
CREATE INDEX IF NOT EXISTS idx_screentest_run_result_metrics_result_id
    ON screentest_run_result_metrics(result_id);

-- Per-node trend: all values of a metric on a specific host over time
CREATE INDEX IF NOT EXISTS idx_screentest_run_result_metrics_hostname_metric
    ON screentest_run_result_metrics(hostname, metric_name)
    WHERE hostname IS NOT NULL;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_run_result_metrics_hostname_metric;
DROP INDEX IF EXISTS idx_screentest_run_result_metrics_result_id;
DROP INDEX IF EXISTS idx_screentest_run_result_metrics_summary_id;
DROP TABLE IF EXISTS screentest_run_result_metrics;
