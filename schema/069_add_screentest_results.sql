-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Create enum types for screentest results
CREATE TYPE screentest_test_status AS ENUM ('PASSED', 'FAILED', 'SKIPPED', 'ERRORED', 'UNKNOWN', 'CANCELLED');
CREATE TYPE screentest_override_type AS ENUM ('RESULT', 'TEST_CASE');

-- Summary table - one record per test execution (links to screentest_runs)
-- Note: run_id is the primary key of screentest_runs (e.g., snst-phase1-abc123)
-- To get workflow orchestration info, JOIN with screentest_runs on run_id
CREATE TABLE IF NOT EXISTS screentest_run_summaries (
    id BIGSERIAL PRIMARY KEY,
    run_id TEXT NOT NULL UNIQUE REFERENCES screentest_runs(run_id) ON DELETE CASCADE,
    test_timestamp TIMESTAMPTZ NOT NULL,
    schema_version TEXT NOT NULL,
    test_type TEXT NOT NULL,
    result_path TEXT NOT NULL, -- Path to combined_results.json
    overall_passed BOOLEAN NOT NULL,
    overridden BOOLEAN NOT NULL DEFAULT FALSE, -- True if result has been manually overridden
    total_tests INT NOT NULL DEFAULT 0,
    passed_tests INT NOT NULL DEFAULT 0,
    failed_tests INT NOT NULL DEFAULT 0,
    skipped_tests INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Indexes for efficient querying of summary
CREATE INDEX idx_screentest_run_summaries_run_id ON screentest_run_summaries(run_id);
CREATE INDEX idx_screentest_run_summaries_timestamp ON screentest_run_summaries(test_timestamp DESC);
CREATE INDEX idx_screentest_run_summaries_test_type ON screentest_run_summaries(test_type);

-- Individual test results - one record per test (may involve multiple hosts)
CREATE TABLE IF NOT EXISTS screentest_run_results (
    id BIGSERIAL PRIMARY KEY,
    summary_id BIGINT NOT NULL REFERENCES screentest_run_summaries(id) ON DELETE CASCADE,
    test_name TEXT NOT NULL, -- Logical test name (e.g., "healthcheck", "nccl_loopback")
    artifact_path TEXT NOT NULL, -- S3 object key for this test's artifact file (v1 only; empty string for v2 results which have no per-test artifact paths)
    status screentest_test_status NOT NULL,
    overridden BOOLEAN NOT NULL DEFAULT FALSE, -- True if status has been manually overridden
    failure_reason TEXT, -- Extracted failure reason
    duration_seconds NUMERIC,
    retry_count INT DEFAULT 0,
    retry_eligible BOOLEAN DEFAULT FALSE, -- From retry/should_retry fields in results
    start_time TIMESTAMPTZ,
    end_time TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Indexes for test result queries
CREATE INDEX idx_screentest_run_results_summary_id ON screentest_run_results(summary_id);
CREATE INDEX idx_screentest_run_results_status ON screentest_run_results(status);
CREATE INDEX idx_screentest_run_results_test_name ON screentest_run_results(test_name);
CREATE INDEX idx_screentest_run_results_overridden ON screentest_run_results(overridden) WHERE overridden = TRUE;

-- Node participation in test results (many-to-many for multi-node tests)
-- For single-node tests like SNST, there will be one row per test result
-- For multi-node tests like MRST/WLST, there will be multiple rows per test result
CREATE TABLE IF NOT EXISTS screentest_run_results_nodes (
    id BIGSERIAL PRIMARY KEY,
    result_id BIGINT NOT NULL REFERENCES screentest_run_results(id) ON DELETE CASCADE,
    hostname TEXT NOT NULL, -- Hostname from test results
    host_status screentest_test_status, -- Status specific to this host (NULL if not applicable)
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Indexes for node queries
CREATE INDEX idx_screentest_run_results_nodes_result_id ON screentest_run_results_nodes(result_id);
CREATE INDEX idx_screentest_run_results_nodes_hostname ON screentest_run_results_nodes(hostname);
CREATE INDEX idx_screentest_run_results_nodes_status ON screentest_run_results_nodes(host_status);

-- Individual failures within a test result (one-to-many relationship)
CREATE TABLE IF NOT EXISTS screentest_test_failures (
    id BIGSERIAL PRIMARY KEY,
    result_id BIGINT NOT NULL REFERENCES screentest_run_results(id) ON DELETE CASCADE,

    -- Failure identification
    test_name TEXT NOT NULL,   -- Test identifier (e.g., "healthcheck", "nccl_loopback", "nvssvt")
    test_step TEXT,            -- Specific step within test (e.g., "hw_drv_gpu_compute_apps", "dgemm", "node_validation"), NULL for simple failures
    error_message TEXT,        -- Specific error message for this failure

    -- LLM-analyzed failure data (one analysis per individual failure)
    normalized_reason TEXT, -- Standardized failure bucket from LLM
    failure_category TEXT,   -- gpu, network, memory, health, infrastructure, software, unknown
    failure_severity TEXT,   -- critical, high, medium, low
    likely_root_cause TEXT, -- Root cause hypothesis for THIS specific failure

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Indexes for failure queries and analytics
CREATE INDEX idx_screentest_test_failures_result_id ON screentest_test_failures(result_id);
CREATE INDEX idx_screentest_test_failures_test_name ON screentest_test_failures(test_name);
CREATE INDEX idx_screentest_test_failures_test_step ON screentest_test_failures(test_step) WHERE test_step IS NOT NULL;
CREATE INDEX idx_screentest_test_failures_category ON screentest_test_failures(failure_category) WHERE failure_category IS NOT NULL;
CREATE INDEX idx_screentest_test_failures_trending ON screentest_test_failures(test_name, failure_category, created_at);

-- Audit table for tracking overrides
CREATE TABLE IF NOT EXISTS screentest_overrides (
    id BIGSERIAL PRIMARY KEY,
    summary_id BIGINT REFERENCES screentest_run_summaries(id) ON DELETE CASCADE,
    result_id BIGINT REFERENCES screentest_run_results(id) ON DELETE CASCADE,
    override_type screentest_override_type NOT NULL,
    performed_by TEXT NOT NULL, -- Username/ID of person who performed override
    override_reason TEXT NOT NULL, -- Explanation for why override was necessary
    original_status screentest_test_status NOT NULL, -- Original status (PASSED/FAILED for RESULT, any status for TEST_CASE)
    new_status screentest_test_status NOT NULL, -- New status after override
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_override_reference CHECK (
        (override_type = 'RESULT' AND summary_id IS NOT NULL AND result_id IS NULL) OR
        (override_type = 'TEST_CASE' AND result_id IS NOT NULL AND summary_id IS NULL)
    ),
    CONSTRAINT chk_result_override_status CHECK (
        override_type != 'RESULT' OR
        (original_status IN ('PASSED', 'FAILED') AND new_status IN ('PASSED', 'FAILED'))
    )
);

-- Indexes for audit queries
CREATE INDEX idx_screentest_overrides_summary_id ON screentest_overrides(summary_id);
CREATE INDEX idx_screentest_overrides_result_id ON screentest_overrides(result_id);
CREATE INDEX idx_screentest_overrides_performed_by ON screentest_overrides(performed_by);
CREATE INDEX idx_screentest_overrides_created_at ON screentest_overrides(created_at DESC);

---- create above / drop below ----

-- Drop indexes for failures table
DROP INDEX IF EXISTS idx_screentest_test_failures_trending;
DROP INDEX IF EXISTS idx_screentest_test_failures_category;
DROP INDEX IF EXISTS idx_screentest_test_failures_test_step;
DROP INDEX IF EXISTS idx_screentest_test_failures_test_name;
DROP INDEX IF EXISTS idx_screentest_test_failures_result_id;

-- Drop failures table
DROP TABLE IF EXISTS screentest_test_failures;

-- Drop indexes for audit table
DROP INDEX IF EXISTS idx_screentest_overrides_created_at;
DROP INDEX IF EXISTS idx_screentest_overrides_performed_by;
DROP INDEX IF EXISTS idx_screentest_overrides_result_id;
DROP INDEX IF EXISTS idx_screentest_overrides_summary_id;

-- Drop indexes for result nodes
DROP INDEX IF EXISTS idx_screentest_run_results_nodes_status;
DROP INDEX IF EXISTS idx_screentest_run_results_nodes_hostname;
DROP INDEX IF EXISTS idx_screentest_run_results_nodes_result_id;

-- Drop indexes for results
DROP INDEX IF EXISTS idx_screentest_run_results_overridden;
DROP INDEX IF EXISTS idx_screentest_run_results_test_name;
DROP INDEX IF EXISTS idx_screentest_run_results_status;
DROP INDEX IF EXISTS idx_screentest_run_results_summary_id;

-- Drop indexes for summary
DROP INDEX IF EXISTS idx_screentest_run_summaries_test_type;
DROP INDEX IF EXISTS idx_screentest_run_summaries_timestamp;
DROP INDEX IF EXISTS idx_screentest_run_summaries_run_id;

-- Drop tables (order matters due to foreign keys)
DROP TABLE IF EXISTS screentest_overrides;
DROP TABLE IF EXISTS screentest_run_results_nodes;
DROP TABLE IF EXISTS screentest_run_results;
DROP TABLE IF EXISTS screentest_run_summaries;

-- Drop enum types
DROP TYPE IF EXISTS screentest_override_type;
DROP TYPE IF EXISTS screentest_test_status;
