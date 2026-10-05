-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add script_name and entrypoint_name (+ supporting index) to screentest_pipeline_runs.
--
-- A pipeline run is identified by the (script_name, entrypoint_name) it executes; the
-- same identity already lives on screentest_pipeline_resets (migration 136). Carrying it
-- on the run row directly lets readers filter and group runs by pipeline once non-touchless
-- pipelines start sharing this table, without joining through script_workflow_runs.
--
-- Types mirror screentest_pipeline_resets: TEXT NOT NULL. No environment has data in
-- this table yet (touchless pipeline is not enabled), so NOT NULL with no DEFAULT is
-- safe.
--
-- The supporting index leads with tenant_uuid so tenant-scoped lookups by pipeline
-- ("runs of this (script, entrypoint) for this tenant") seek on the leading column
-- rather than scanning.

ALTER TABLE screentest_pipeline_runs ADD COLUMN script_name     TEXT NOT NULL;
ALTER TABLE screentest_pipeline_runs ADD COLUMN entrypoint_name TEXT NOT NULL;

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_runs_tenant_script_entrypoint
    ON screentest_pipeline_runs (tenant_uuid, script_name, entrypoint_name);

-- Drop current_reservation from screentest_pipeline_node_state.
--
-- The slurm reservation a node sits in is owned by slurm, not by the pipeline. Caching
-- it on the projection makes the column drift-prone: slurm can move a node at any time
-- without a corresponding pipeline event, leaving node_state.current_reservation stale.
--
-- Move history is preserved on screentest_pipeline_node_transitions via from_reservation
-- and to_reservation columns (event records the pipeline owns by construction). Callers
-- that need the live reservation should join against the slurm tables instead.
--
-- Postgres auto-drops the dependent idx_screentest_pipeline_node_state_tenant_reservation
-- index when the column is removed; the down-migration restores both.

ALTER TABLE screentest_pipeline_node_state DROP COLUMN current_reservation;

---- create above / drop below ----

ALTER TABLE screentest_pipeline_node_state ADD COLUMN current_reservation TEXT;
CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_state_tenant_reservation
    ON screentest_pipeline_node_state(tenant_uuid, current_reservation);

DROP INDEX IF EXISTS idx_screentest_pipeline_runs_tenant_script_entrypoint;

ALTER TABLE screentest_pipeline_runs DROP COLUMN entrypoint_name;
ALTER TABLE screentest_pipeline_runs DROP COLUMN script_name;
