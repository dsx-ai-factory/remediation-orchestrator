-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- The original FKs only reference the surrogate id (e.g. pipeline_run_id), so the schema
-- can't tell whether a write anchors a child row under the same tenant as its parent
--
-- a wrong-tenant writer that knows a valid id from another tenant would otherwise produce
-- a poisoned row that satisfies the FK but breaks every tenant-scoped reader
--
-- this migration:
--   1. Adds UNIQUE (tenant_uuid, id) on each parent pipeline table so the composite FK
--      has a target. Existing PKs on (id) stay in place — these are additive constraints,
--      not PK swaps
--   2. Replaces the surrogate-only FKs between pipeline tables with composite FKs that
--      include tenant_uuid, so the schema itself rejects cross-tenant references
--
-- Reference chain (composite FKs added):
--   screentest_pipeline_runs(tenant_uuid, id)
--     ^- screentest_pipeline_node_transitions(tenant_uuid, pipeline_run_id)
--   screentest_pipeline_node_transitions(tenant_uuid, id)
--     ^- screentest_pipeline_node_state(tenant_uuid, last_transition_id)

ALTER TABLE screentest_pipeline_runs
    ADD CONSTRAINT screentest_pipeline_runs_tenant_id_key UNIQUE (tenant_uuid, id);

ALTER TABLE screentest_pipeline_node_transitions
    ADD CONSTRAINT screentest_pipeline_node_transitions_tenant_id_key UNIQUE (tenant_uuid, id);

-- screentest_pipeline_node_transitions(pipeline_run_id) -> screentest_pipeline_runs(id)
ALTER TABLE screentest_pipeline_node_transitions
    DROP CONSTRAINT IF EXISTS screentest_pipeline_node_transitions_pipeline_run_id_fkey;
ALTER TABLE screentest_pipeline_node_transitions
    ADD CONSTRAINT screentest_pipeline_node_transitions_pipeline_run_id_fkey
    FOREIGN KEY (tenant_uuid, pipeline_run_id)
    REFERENCES screentest_pipeline_runs(tenant_uuid, id);

-- screentest_pipeline_node_state(last_transition_id) -> screentest_pipeline_node_transitions(id)
-- last_transition_id is nullable; with MATCH SIMPLE (default) the FK is not enforced when
-- last_transition_id is NULL, even though tenant_uuid is NOT NULL — so node_state rows that
-- haven't yet been anchored to a transition still validate
ALTER TABLE screentest_pipeline_node_state
    DROP CONSTRAINT IF EXISTS screentest_pipeline_node_state_last_transition_id_fkey;
ALTER TABLE screentest_pipeline_node_state
    ADD CONSTRAINT screentest_pipeline_node_state_last_transition_id_fkey
    FOREIGN KEY (tenant_uuid, last_transition_id)
    REFERENCES screentest_pipeline_node_transitions(tenant_uuid, id);

---- create above / drop below ----

ALTER TABLE screentest_pipeline_node_state
    DROP CONSTRAINT IF EXISTS screentest_pipeline_node_state_last_transition_id_fkey;
ALTER TABLE screentest_pipeline_node_state
    ADD CONSTRAINT screentest_pipeline_node_state_last_transition_id_fkey
    FOREIGN KEY (last_transition_id) REFERENCES screentest_pipeline_node_transitions(id);

ALTER TABLE screentest_pipeline_node_transitions
    DROP CONSTRAINT IF EXISTS screentest_pipeline_node_transitions_pipeline_run_id_fkey;
ALTER TABLE screentest_pipeline_node_transitions
    ADD CONSTRAINT screentest_pipeline_node_transitions_pipeline_run_id_fkey
    FOREIGN KEY (pipeline_run_id) REFERENCES screentest_pipeline_runs(id);

ALTER TABLE screentest_pipeline_node_transitions
    DROP CONSTRAINT IF EXISTS screentest_pipeline_node_transitions_tenant_id_key;

ALTER TABLE screentest_pipeline_runs
    DROP CONSTRAINT IF EXISTS screentest_pipeline_runs_tenant_id_key;
