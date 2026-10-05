-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- PRISM failure classification (DCA-7974): move per-failure classification ownership metadata
-- out of screentest_test_failures and into a dedicated 1:1 aux table.
--
-- Failure rows describe what failed (test_name, error_message, test_step, created_at).
-- Classification rows describe how an external classifier evaluated the failure
-- (regex pre-classifier, AI agent). Splitting them mirrors the existing 1:1 aux-table
-- pattern used by screentest_classification_corrections, screentest_classification_metrics,
-- and screentest_run_analyses in the same module.
--
-- failure_id as the table's PRIMARY KEY natively enforces "first classifier wins" — a
-- second classifier attempting INSERT hits the PK conflict. Callers use
-- INSERT ... ON CONFLICT (failure_id) DO NOTHING for first-claim semantics. State
-- transitions within an existing classification row use UPDATE.
--
-- Pending = absence of a row in this table. The state CHECK enumerates only the seven
-- terminal/in-progress states; 'pending' is implicit.
CREATE TABLE IF NOT EXISTS screentest_failure_classifications (
    failure_id        BIGINT       PRIMARY KEY REFERENCES screentest_test_failures(id) ON DELETE CASCADE,
    state             TEXT         NOT NULL
        CHECK (state IN (
            'regex_matched',
            'regex_unmatched',
            'agent_running',
            'agent_classified',
            'agent_errored',
            'agent_capped',
            'unclassifiable'
        )),
    source            TEXT
        CHECK (source IS NULL OR source IN ('regex', 'agent')),
    confidence        DOUBLE PRECISION,
    shadow_agent_category   TEXT,
    shadow_agent_confidence DOUBLE PRECISION,
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT NOW(),

    -- (state, source) coupling: the regex-path states pair with source='regex'
    -- or NULL (NULL on regex_unmatched, where regex disclaimed and the agent
    -- has not yet claimed). agent_running has source NULL until the agent
    -- transitions to a terminal state. agent_classified / agent_errored /
    -- agent_capped pair with source='agent'. unclassifiable can come from
    -- either path. Without this CHECK, a writer could persist a row like
    -- state='regex_matched', source='agent' which is internally inconsistent.
    CONSTRAINT screentest_failure_classifications_state_source_couple CHECK (
        (state = 'regex_matched'    AND source = 'regex')
        OR (state = 'regex_unmatched'  AND source IS NULL)
        OR (state = 'agent_running'    AND source IS NULL)
        OR (state = 'agent_classified' AND source = 'agent')
        OR (state = 'agent_errored'    AND source = 'agent')
        OR (state = 'agent_capped'     AND source = 'agent')
        OR (state = 'unclassifiable'   AND (source IS NULL OR source = 'agent'))
    )
);

COMMENT ON TABLE screentest_failure_classifications IS
    'Per-failure classification ownership metadata. PK on failure_id natively enforces "first classifier wins" via INSERT ... ON CONFLICT (failure_id) DO NOTHING. Absence of row = failure has not been processed by any classifier (pending). Distinct from screentest_classification_corrections (operator corrections) and screentest_classification_metrics (token-cost metrics).';

-- No standalone index on state. Scoped queries filter by summary_id first via
-- the existing idx_screentest_test_failures_result_id (failures→results) +
-- screentest_run_results.summary_id, then JOIN classifications via the PK and
-- apply the state predicate post-JOIN. The terminal-state paths (shadow-mode,
-- idempotency skip) would be excluded from any partial predicate anyway.
-- Add a targeted index when a concrete query produces EXPLAIN ANALYZE evidence
-- that it needs one. Same rationale as migration 120 had for the original
-- column placement.

-- Auto-maintain updated_at when state changes so operators can audit when a failure
-- was (re)classified and detect stuck agent_running rows from crashed workflows.
-- Reuses screentest_set_updated_at() from schema/092_add_screentest_orchestration_schema.sql,
-- already used for screentest_run_analyses in migration 120. The WHEN clause
-- guards against bumping updated_at on no-op state UPDATEs and on writes that
-- only touch non-state columns (confidence, shadow_agent_*).
CREATE OR REPLACE TRIGGER trg_screentest_failure_classifications_updated_at
    BEFORE UPDATE OF state ON screentest_failure_classifications
    FOR EACH ROW
    WHEN (OLD.state IS DISTINCT FROM NEW.state)
    EXECUTE FUNCTION screentest_set_updated_at();

-- Drop the old per-failure trigger and function before removing the columns it watches.
DROP TRIGGER IF EXISTS trg_screentest_test_failures_classification_updated_at ON screentest_test_failures;
DROP FUNCTION IF EXISTS screentest_set_classification_updated_at();

-- Remove the moved columns from the parent table. Existing rows hold default values
-- (classification_state='pending', everything else NULL or NOW()) that map cleanly onto
-- "absence of row in screentest_failure_classifications" under the new schema.
ALTER TABLE screentest_test_failures
    DROP COLUMN IF EXISTS classification_updated_at,
    DROP COLUMN IF EXISTS shadow_agent_confidence,
    DROP COLUMN IF EXISTS shadow_agent_category,
    DROP COLUMN IF EXISTS classification_confidence,
    DROP COLUMN IF EXISTS classifier_source,
    DROP COLUMN IF EXISTS classification_state;

---- create above / drop below ----

-- Restore the columns on screentest_test_failures with the same defaults migration 120 used.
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

DROP TRIGGER IF EXISTS trg_screentest_failure_classifications_updated_at ON screentest_failure_classifications;
DROP TABLE IF EXISTS screentest_failure_classifications;
