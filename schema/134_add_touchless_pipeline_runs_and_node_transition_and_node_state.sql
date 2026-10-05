-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Screentest pipeline state persistence (v1, node-only scope).
-- These tables should only be used by the screentest pipeline, not manually triggered screen test runs.
-- Schema: one anchor + one event log + one projection.
--
--   screentest_pipeline_runs (anchor)
--      |-- FK
--      |-- screentest_pipeline_node_transitions  --->  screentest_pipeline_node_state
--

DO $$
BEGIN
    if not exists (select 1 from pg_type where typname = 'screentest_pipeline_node_transition_type') then
        create type screentest_pipeline_node_transition_type as enum (
            'EXCLUDED', -- node can be filtered out / excluded from some / all phases
            'ROUTED_TO_BREAKFIX',
            'ROUTED_TO_UNHEALTHY',
            'MOVED_TO_NEXT_PHASE_RESERVATION', -- node is moved to a different reservation for the next phase
            'MOVED_TO_HEALTHY',
            'PHASE_STARTED',
            'PHASE_PASSED',
            'PHASE_FAILED',
            'PHASE_ERRORED',
            'PHASE_SKIPPED',
            'PHASE_CANCELED'
        );
    end if;
END
$$;

DO $$
BEGIN
    if not exists (select 1 from pg_type where typname = 'screentest_pipeline_phase_type') then
        create type screentest_pipeline_phase_type as enum (
            'NONE', -- not in any phase
            'SNST',
            'MNST',
            'MRST',
            'WLST'
        );
    end if;
END
$$;

DO $$
BEGIN
    if not exists (select 1 from pg_type where typname = 'screentest_pipeline_reason_code_type') then
        create type screentest_pipeline_reason_code_type as enum (
            'NONE', -- no reason code
            'SLURM_UNHEALTHY',
            'NODE_LOCKED',
            'NODE_NOT_ELIGIBLE',
            'FAILURE_CAP_EXCEEDED'
        );
    end if;
END
$$;

DO $$
BEGIN
    if not exists (select 1 from pg_type where typname = 'screentest_pipeline_phase_status_type') then
        create type screentest_pipeline_phase_status_type as enum (
            'NONE', -- no phase status
            'DISCOVERED', -- node is discovered by the pipeline
            'PASSED', -- phase passed
            'FAILED', -- phase failed
            'ERRORED',
            'SKIPPED',
            'CANCELED',
            'IN_PROGRESS' -- phase is running
        );
    end if;
END
$$;

-- ─── Anchor: pipeline runs ────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS screentest_pipeline_runs (
    id                     BIGSERIAL    PRIMARY KEY, -- pipeline run id: each pipeline run has many node transitions
    tenant_uuid            UUID         NOT NULL,
    script_workflow_run_id BIGINT       NOT NULL REFERENCES script_workflow_runs(id),
    created_at             TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    UNIQUE (script_workflow_run_id)
);

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_runs_tenant
    ON screentest_pipeline_runs(tenant_uuid);

-- ─── Node Event log: per-node transitions ──────────────────────────────────────
CREATE TABLE IF NOT EXISTS screentest_pipeline_node_transitions (
    id                          BIGSERIAL    PRIMARY KEY, -- node transition id: each node transition has a unique id
    tenant_uuid                 UUID         NOT NULL,
    pipeline_run_id             BIGINT       NOT NULL REFERENCES screentest_pipeline_runs(id),
    datacenter_node_id          TEXT         NOT NULL, -- node serial number
    hostname                    TEXT, -- the current hostname of the node when the transition occurred
    domain_name                 TEXT, -- observed Slurm domain label at transition time; display grouping only, not durable identity
    transition_type             screentest_pipeline_node_transition_type NOT NULL,
    from_reservation            TEXT,
    to_reservation              TEXT,
    phase                       screentest_pipeline_phase_type NOT NULL DEFAULT 'NONE',
    test_workflow_name          TEXT, -- per-test attribution (e.g. `workload_screen_test_nemo_only`)
    screentest_orchestration_id TEXT, -- can be NULL for some transitions (e.g. EXCLUDED)
    reason_code                 screentest_pipeline_reason_code_type NOT NULL DEFAULT 'NONE',
    reason                      TEXT, -- free-text human detail
    created_at                  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),

    -- Idempotency: a single pipeline run can produce at most one transition of
    -- a given (type, phase) per node. Replays via Temporal restarts dedupe via
    -- INSERT ... ON CONFLICT DO NOTHING against this constraint.
    UNIQUE (pipeline_run_id, datacenter_node_id, transition_type, phase)
);

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_tenant
    ON screentest_pipeline_node_transitions(tenant_uuid);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_node_time
    ON screentest_pipeline_node_transitions(datacenter_node_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_pipeline_run
    ON screentest_pipeline_node_transitions(pipeline_run_id);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_domain_name_time
    ON screentest_pipeline_node_transitions(domain_name, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_type_time
    ON screentest_pipeline_node_transitions(transition_type, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_phase_type_time
    ON screentest_pipeline_node_transitions(phase, transition_type, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_orchestration
    ON screentest_pipeline_node_transitions(screentest_orchestration_id);

-- ─── Projection: per-node state ───────────────────────────────────────────
CREATE TABLE IF NOT EXISTS screentest_pipeline_node_state (
    datacenter_node_id                  TEXT          PRIMARY KEY,
    tenant_uuid                         UUID          NOT NULL,
    hostname                            TEXT, -- the current hostname of the node when the state was last updated
    domain_name                         TEXT, -- observed domain label for display grouping; not durable identity
    current_reservation                 TEXT, -- the current reservation the node is in when the state was last updated
    current_phase                       screentest_pipeline_phase_type NOT NULL DEFAULT 'NONE',
    current_phase_status                screentest_pipeline_phase_status_type NOT NULL DEFAULT 'NONE', -- this is not screen test status
    current_test_workflow_name          TEXT,
    current_screentest_orchestration_id TEXT, -- can be NULL if the node is not in a screen test run
    next_step                           screentest_pipeline_phase_type NOT NULL DEFAULT 'NONE',
    last_transition_id                  BIGINT        REFERENCES screentest_pipeline_node_transitions(id),
    last_transition_at                  TIMESTAMPTZ   NOT NULL,
    updated_at                          TIMESTAMPTZ   NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_state_tenant_phase
    ON screentest_pipeline_node_state(tenant_uuid, current_phase);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_state_tenant_reservation
    ON screentest_pipeline_node_state(tenant_uuid, current_reservation);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_state_current_phase_status
    ON screentest_pipeline_node_state(tenant_uuid, current_phase_status);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_state_tenant_domain_name
    ON screentest_pipeline_node_state(tenant_uuid, domain_name);
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_state_stalled
    ON screentest_pipeline_node_state(tenant_uuid, last_transition_at);

CREATE OR REPLACE TRIGGER trg_screentest_pipeline_node_state_updated_at
    BEFORE UPDATE ON screentest_pipeline_node_state
    FOR EACH ROW
    EXECUTE FUNCTION screentest_set_updated_at();

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_pipeline_node_state_stalled;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_state_tenant_domain_name;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_state_current_phase_status;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_state_tenant_reservation;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_state_tenant_phase;
DROP TABLE IF EXISTS screentest_pipeline_node_state;

DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_orchestration;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_phase_type_time;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_type_time;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_domain_name_time;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_pipeline_run;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_node_time;
DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_tenant;
DROP TABLE IF EXISTS screentest_pipeline_node_transitions;

DROP INDEX IF EXISTS idx_screentest_pipeline_runs_tenant;
DROP TABLE IF EXISTS screentest_pipeline_runs;

DROP TYPE IF EXISTS screentest_pipeline_phase_status_type;
DROP TYPE IF EXISTS screentest_pipeline_reason_code_type;
DROP TYPE IF EXISTS screentest_pipeline_phase_type;
DROP TYPE IF EXISTS screentest_pipeline_node_transition_type;
