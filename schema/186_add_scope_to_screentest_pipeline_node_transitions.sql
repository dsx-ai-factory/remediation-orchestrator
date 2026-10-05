-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Give screentest_pipeline_node_transitions its own scope columns, matching
-- screentest_pipeline_node_state (migration 144). This lets administrative markers such
-- as RESET exist without a pipeline run, and lets GetNodeTransitions scope on the row
-- itself instead of joining screentest_pipeline_runs.
--
-- Backfill existing rows from their run's scope. The touchless pipeline is not enabled in
-- any environment, so this table is effectively empty; NOT NULL DEFAULT '' is safe.
ALTER TABLE screentest_pipeline_node_transitions
    ADD COLUMN script_name     TEXT NOT NULL DEFAULT '',
    ADD COLUMN entrypoint_name TEXT NOT NULL DEFAULT '';

UPDATE screentest_pipeline_node_transitions AS t
SET script_name     = runs.script_name,
    entrypoint_name = runs.entrypoint_name
FROM screentest_pipeline_runs AS runs
WHERE runs.id = t.pipeline_run_id;

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_transitions_tenant_script_entrypoint
    ON screentest_pipeline_node_transitions (tenant_uuid, script_name, entrypoint_name);

-- Reset markers are not part of any pipeline run.
ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN pipeline_run_id DROP NOT NULL;

-- Defensively drop any duplicate RESET markers on the natural key before the unique index.
-- RESET is new in migration 185, so none should exist yet, but a retried reset activity
-- under an intermediate schema (before this index existed) could have inserted duplicates
-- that would make CREATE UNIQUE INDEX fail. Keep the earliest physical row per key.
DELETE FROM screentest_pipeline_node_transitions AS a
    USING screentest_pipeline_node_transitions AS b
WHERE a.transition_type = 'RESET'
  AND b.transition_type = 'RESET'
  AND a.ctid > b.ctid
  AND a.tenant_uuid        = b.tenant_uuid
  AND a.script_name        = b.script_name
  AND a.entrypoint_name    = b.entrypoint_name
  AND a.datacenter_node_id = b.datacenter_node_id
  AND a.created_at         = b.created_at;

-- The existing conflict key (pipeline_run_id, datacenter_node_id, transition_type, phase)
-- cannot dedupe RESET markers because their pipeline_run_id is NULL and NULLs are distinct
-- in a unique index. Reset markers pin created_at to the workflow-captured reset_at, so a
-- retried reset activity collides on this partial index and DO NOTHING applies.
CREATE UNIQUE INDEX IF NOT EXISTS uq_screentest_pipeline_node_transitions_reset
    ON screentest_pipeline_node_transitions
        (tenant_uuid, script_name, entrypoint_name, datacenter_node_id, transition_type, created_at)
    WHERE transition_type = 'RESET';

---- create above / drop below ----

DROP INDEX IF EXISTS uq_screentest_pipeline_node_transitions_reset;

-- Down-migration assumes no RESET markers remain; SET NOT NULL fails otherwise (expected
-- when reverting a state that used the feature).
ALTER TABLE screentest_pipeline_node_transitions
    ALTER COLUMN pipeline_run_id SET NOT NULL;

DROP INDEX IF EXISTS idx_screentest_pipeline_node_transitions_tenant_script_entrypoint;

ALTER TABLE screentest_pipeline_node_transitions
    DROP COLUMN entrypoint_name,
    DROP COLUMN script_name;
