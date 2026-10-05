-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- PRISM failure classification (DCA-7973): lifecycle columns on screentest_test_failures,
-- plus corrections, cost metrics, and run-analyses tables.

-- Per-failure lifecycle columns on the existing failures table.
-- classification_confidence holds the classifier's self-reported score (regex rules write
-- 0.60–0.90; agent writes 0.0–1.0). No CHECK constraint: values are scoring weights, not
-- calibrated probabilities. shadow_agent_* are written only when shadow-mode is enabled
-- (failure_classification_shadow_mode_enabled) to measure regex/agent agreement without
-- overwriting the primary classification.
ALTER TABLE screentest_test_failures
    ADD COLUMN IF NOT EXISTS classification_state TEXT NOT NULL DEFAULT 'pending'
        CHECK (classification_state IN (
            'pending',
            'regex_matched',
            'regex_unmatched',
            'agent_running',
            'agent_classified',
            'agent_errored',
            'agent_capped',
            'unclassifiable'
        )),
    ADD COLUMN IF NOT EXISTS classifier_source TEXT
        CHECK (classifier_source IS NULL OR classifier_source IN ('regex', 'agent')),
    ADD COLUMN IF NOT EXISTS classification_confidence DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS shadow_agent_category TEXT,
    ADD COLUMN IF NOT EXISTS shadow_agent_confidence DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS classification_updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Auto-maintain classification_updated_at when classification_state changes so
-- operators can audit when a failure was (re)classified and detect stuck
-- agent_running rows from crashed workflows. Shadow and confidence writes
-- don't move the primary state, so they don't update this column.
CREATE OR REPLACE FUNCTION screentest_set_classification_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.classification_updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE TRIGGER trg_screentest_test_failures_classification_updated_at
    BEFORE UPDATE OF classification_state ON screentest_test_failures
    FOR EACH ROW
    WHEN (OLD.classification_state IS DISTINCT FROM NEW.classification_state)
    EXECUTE FUNCTION screentest_set_classification_updated_at();

-- No index on classification_state. Scoped queries filter by summary_id first via
-- idx_screentest_test_failures_result_id and apply the state predicate post-JOIN;
-- the terminal-state paths (shadow-mode, idempotency skip) would be excluded from
-- any partial predicate anyway. Add a targeted index when a concrete query
-- produces EXPLAIN ANALYZE evidence that it needs one.

-- Operator-correction feedback. UNIQUE on failure_id enforces one correction per failure,
-- which the correction-capture write path relies on for ON CONFLICT DO UPDATE semantics.
CREATE TABLE IF NOT EXISTS screentest_classification_corrections (
    id                            BIGSERIAL    PRIMARY KEY,
    failure_id                    BIGINT       NOT NULL UNIQUE REFERENCES screentest_test_failures(id) ON DELETE CASCADE,
    classification_category       TEXT         NOT NULL,
    original_category             TEXT,
    mapped_from_override_category TEXT,
    corrected_by                  TEXT         NOT NULL,
    corrected_at                  TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE screentest_classification_corrections IS
    'Operator corrections to screen-test failure classifications (AI category -> operator-confirmed category). Distinct from screentest_overrides, which records PASS/FAIL binary overrides. Read by the per-failure agent classifier as few-shot input.';

-- Per-invocation cost metrics for per-failure agent classification and run-level
-- agent recommendation calls. Regex classification does NOT write here; regex
-- timing lives in the existing screentest_metrics module.
CREATE TABLE IF NOT EXISTS screentest_classification_metrics (
    id            BIGSERIAL    PRIMARY KEY,
    failure_id    BIGINT       REFERENCES screentest_test_failures(id) ON DELETE CASCADE,
    summary_id    BIGINT       NOT NULL REFERENCES screentest_run_summaries(id) ON DELETE CASCADE,
    step          TEXT         NOT NULL CHECK (step IN ('agent_classification', 'agent_recommendation')),
    tokens_input  BIGINT       NOT NULL DEFAULT 0,
    tokens_output BIGINT       NOT NULL DEFAULT 0,
    iterations    INT          NOT NULL DEFAULT 0,
    duration_ms   BIGINT       NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    -- agent_classification has two valid shapes: per-failure (failure_id+summary_id
    -- set) and workflow-level summary (summary_id only). agent_recommendation is
    -- run-level only, so failure_id must be NULL.
    CHECK (step = 'agent_classification' OR failure_id IS NULL)
);

COMMENT ON TABLE screentest_classification_metrics IS
    'Per-invocation token-cost and timing metrics for per-failure agent classification and run-level agent recommendation calls. Distinct from screentest_run_result_metrics (per-test measured metrics emitted by the test itself).';

CREATE INDEX IF NOT EXISTS idx_screentest_classification_metrics_failure_id
    ON screentest_classification_metrics(failure_id)
    WHERE failure_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_screentest_classification_metrics_summary_id
    ON screentest_classification_metrics(summary_id);

-- Run-level recommendation output. One row per summary.
CREATE TABLE IF NOT EXISTS screentest_run_analyses (
    id                    BIGSERIAL    PRIMARY KEY,
    summary_id            BIGINT       NOT NULL UNIQUE REFERENCES screentest_run_summaries(id) ON DELETE CASCADE,
    recommendation        TEXT,
    summary_text          TEXT,
    root_cause_synthesis  TEXT,
    status                TEXT         NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'running', 'completed', 'failed')),
    status_reason         TEXT,
    created_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE screentest_run_analyses IS
    'Run-level PRISM recommendation output written by ScreenTestRunAnalysisWorkflow. One row per screen-test summary. status=failed surfaces as "Analysis failed, retry available" in the UI.';

-- Auto-maintain updated_at on row update (follows the screentest module convention;
-- screentest_set_updated_at() is defined in schema/092_add_screentest_orchestration_schema.sql).
CREATE OR REPLACE TRIGGER trg_screentest_run_analyses_updated_at
    BEFORE UPDATE ON screentest_run_analyses
    FOR EACH ROW
    EXECUTE FUNCTION screentest_set_updated_at();

---- create above / drop below ----

DROP TRIGGER IF EXISTS trg_screentest_run_analyses_updated_at ON screentest_run_analyses;
DROP TABLE IF EXISTS screentest_run_analyses;

DROP TRIGGER IF EXISTS trg_screentest_test_failures_classification_updated_at ON screentest_test_failures;
DROP FUNCTION IF EXISTS screentest_set_classification_updated_at();

DROP INDEX IF EXISTS idx_screentest_classification_metrics_summary_id;
DROP INDEX IF EXISTS idx_screentest_classification_metrics_failure_id;
DROP TABLE IF EXISTS screentest_classification_metrics;

DROP TABLE IF EXISTS screentest_classification_corrections;

ALTER TABLE screentest_test_failures
    DROP COLUMN IF EXISTS classification_updated_at,
    DROP COLUMN IF EXISTS shadow_agent_confidence,
    DROP COLUMN IF EXISTS shadow_agent_category,
    DROP COLUMN IF EXISTS classification_confidence,
    DROP COLUMN IF EXISTS classifier_source,
    DROP COLUMN IF EXISTS classification_state;
