-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

DO $$
BEGIN
    if not exists (select 1 from pg_type where typname = 'screentest_workflow_status') then
        create type screentest_workflow_status as enum (
            'NOT_STARTED',
            'RUNNING',
            'COMPLETED',
            'FAILED',
            'CANCELED',
            'TERMINATED',
            'TIMED_OUT'
        );
    end if;
END
$$;

-- screentest_test_status was created in 069; add 'RUNNING' for screentest_runs, screentest_phase_runs, screentest_node_group_runs
-- (ALTER TYPE ADD VALUE cannot run inside a PL/pgSQL DO block)
ALTER TYPE screentest_test_status ADD VALUE IF NOT EXISTS 'RUNNING';
ALTER TYPE screentest_test_status ADD VALUE IF NOT EXISTS 'SCHEDULED';

CREATE OR REPLACE FUNCTION screentest_set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

ALTER TABLE screentest_runs
    ADD COLUMN IF NOT EXISTS status               screentest_workflow_status NOT NULL DEFAULT 'NOT_STARTED',
    ADD COLUMN IF NOT EXISTS started_at           TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS completed_at         TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS script_id            UUID,
    ADD COLUMN IF NOT EXISTS phase_count          INTEGER,
    ADD COLUMN IF NOT EXISTS node_count           INTEGER,
    ADD COLUMN IF NOT EXISTS result_groups_count  INTEGER,
    ADD COLUMN IF NOT EXISTS fail_summaries       JSONB,
    ADD COLUMN IF NOT EXISTS converged_list       JSONB
    ;

CREATE OR REPLACE TRIGGER trg_screentest_runs_updated_at
    BEFORE UPDATE ON screentest_runs
    FOR EACH ROW
    EXECUTE FUNCTION screentest_set_updated_at();

CREATE TABLE IF NOT EXISTS screentest_phase_runs (
    id                BIGSERIAL                  PRIMARY KEY,
    screentest_run_id TEXT                       NOT NULL REFERENCES screentest_runs(run_id) ON DELETE CASCADE,
    workflow_id       TEXT                       NOT NULL,
    run_id            TEXT,
    phase_number      INT                        NOT NULL,
    phase_name        TEXT,
    status            screentest_workflow_status NOT NULL DEFAULT 'NOT_STARTED',
    started_at        TIMESTAMPTZ,
    completed_at      TIMESTAMPTZ,
    created_at        TIMESTAMPTZ                NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        TIMESTAMPTZ                NOT NULL DEFAULT CURRENT_TIMESTAMP,
    input             JSONB                      NOT NULL DEFAULT '{}',  -- PhaseRunInput (write-once: groups, config)
    phase_state       JSONB                      NOT NULL DEFAULT '{}',  -- tracker.Phase snapshot for this row
    CONSTRAINT uq_screentest_phase_runs_run_phase UNIQUE (screentest_run_id, phase_number)
);

CREATE INDEX IF NOT EXISTS idx_screentest_phase_runs_workflow_id
    ON screentest_phase_runs(workflow_id);

CREATE OR REPLACE TRIGGER trg_screentest_phase_runs_updated_at
    BEFORE UPDATE ON screentest_phase_runs
    FOR EACH ROW
    EXECUTE FUNCTION screentest_set_updated_at();

CREATE TABLE IF NOT EXISTS screentest_node_group_runs (
    id               BIGSERIAL                  PRIMARY KEY,
    phase_run_id     BIGINT                     NOT NULL REFERENCES screentest_phase_runs(id) ON DELETE CASCADE,
    workflow_id      TEXT                       NOT NULL,
    run_id           TEXT,
    node_hostnames   TEXT[],
    status           screentest_workflow_status NOT NULL DEFAULT 'NOT_STARTED',
    test_status      screentest_test_status,
    group_id         TEXT,
    group_type       TEXT,
    error            TEXT,
    validator_result JSONB,
    started_at       TIMESTAMPTZ,
    completed_at     TIMESTAMPTZ,
    created_at       TIMESTAMPTZ                NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at       TIMESTAMPTZ                NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_screentest_node_group_runs_phase_run_id
    ON screentest_node_group_runs(phase_run_id);
CREATE INDEX IF NOT EXISTS idx_screentest_node_group_runs_workflow_id
    ON screentest_node_group_runs(workflow_id);

CREATE OR REPLACE TRIGGER trg_screentest_node_group_runs_updated_at
    BEFORE UPDATE ON screentest_node_group_runs
    FOR EACH ROW
    EXECUTE FUNCTION screentest_set_updated_at();

---- create above / drop below ----

DROP TRIGGER IF EXISTS trg_screentest_node_group_runs_updated_at ON screentest_node_group_runs;
DROP INDEX IF EXISTS idx_screentest_node_group_runs_phase_run_id;
DROP TABLE IF EXISTS screentest_node_group_runs;

DROP TRIGGER IF EXISTS trg_screentest_phase_runs_updated_at ON screentest_phase_runs;
DROP INDEX IF EXISTS idx_screentest_phase_runs_workflow_id;
DROP TABLE IF EXISTS screentest_phase_runs;

DROP TRIGGER IF EXISTS trg_screentest_runs_updated_at ON screentest_runs;
ALTER TABLE screentest_runs
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS started_at,
    DROP COLUMN IF EXISTS completed_at,
    DROP COLUMN IF EXISTS script_id,
    DROP COLUMN IF EXISTS phase_count,
    DROP COLUMN IF EXISTS node_count,
    DROP COLUMN IF EXISTS result_groups_count,
    DROP COLUMN IF EXISTS fail_summaries,
    DROP COLUMN IF EXISTS converged_list;

DROP FUNCTION IF EXISTS screentest_set_updated_at() CASCADE;
-- screentest_test_status belongs to 069; postgres cannot drop enum values, leave 'RUNNING' in place
DROP TYPE IF EXISTS screentest_workflow_status;
