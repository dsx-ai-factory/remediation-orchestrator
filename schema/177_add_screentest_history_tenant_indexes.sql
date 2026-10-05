-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

---- tern: disable-tx ----

-- Rebuild all secondary indexes on screentest_history to lead with tenant_uuid.
-- Migration 173 added tenant_uuid and rebuilt the PK as (tenant_uuid, id), but left every
-- secondary index single-column. With multiple tenants, queries filtered by tenant_uuid +
-- hostname/run_id/etc. would post-filter across all tenants' rows via the old indexes.
--
-- Strategy: create new tenant-leading indexes under _new names first (old indexes remain live,
-- no coverage gap), then drop the old single-column indexes, then rename the new ones to the
-- canonical names. The renames are metadata-only and instantaneous.

-- Phase 1: build new tenant-leading indexes while old indexes still serve queries.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_hostname_new
    ON screentest_history(tenant_uuid, hostname);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_hostname_occurred_at_new
    ON screentest_history(tenant_uuid, hostname, occurred_at DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_occurred_at_new
    ON screentest_history(tenant_uuid, occurred_at DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_orchestration_id_new
    ON screentest_history(tenant_uuid, orchestration_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_hierarchy_new
    ON screentest_history(tenant_uuid, orchestration_id, phase_number, group_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_run_id_new
    ON screentest_history(tenant_uuid, run_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_datacenter_node_id_new
    ON screentest_history(tenant_uuid, datacenter_node_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_phase_name_new
    ON screentest_history(tenant_uuid, phase_name, hostname, occurred_at DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_phase_number_new
    ON screentest_history(tenant_uuid, phase_number);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_group_id_new
    ON screentest_history(tenant_uuid, group_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_entity_type_new
    ON screentest_history(tenant_uuid, entity_type);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_event_type_new
    ON screentest_history(tenant_uuid, event_type);

-- Phase 2: drop old single-column indexes (new indexes now serve all queries).
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_hostname;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_hostname_occurred_at;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_occurred_at;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_orchestration_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_hierarchy;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_run_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_datacenter_node_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_phase_name;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_phase_number;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_group_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_entity_type;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_event_type;

-- Phase 3: rename new indexes to canonical names (metadata-only, instantaneous).
ALTER INDEX IF EXISTS idx_screentest_history_hostname_new             RENAME TO idx_screentest_history_hostname;
ALTER INDEX IF EXISTS idx_screentest_history_hostname_occurred_at_new RENAME TO idx_screentest_history_hostname_occurred_at;
ALTER INDEX IF EXISTS idx_screentest_history_occurred_at_new          RENAME TO idx_screentest_history_occurred_at;
ALTER INDEX IF EXISTS idx_screentest_history_orchestration_id_new     RENAME TO idx_screentest_history_orchestration_id;
ALTER INDEX IF EXISTS idx_screentest_history_hierarchy_new            RENAME TO idx_screentest_history_hierarchy;
ALTER INDEX IF EXISTS idx_screentest_history_run_id_new               RENAME TO idx_screentest_history_run_id;
ALTER INDEX IF EXISTS idx_screentest_history_datacenter_node_id_new   RENAME TO idx_screentest_history_datacenter_node_id;
ALTER INDEX IF EXISTS idx_screentest_history_phase_name_new           RENAME TO idx_screentest_history_phase_name;
ALTER INDEX IF EXISTS idx_screentest_history_phase_number_new         RENAME TO idx_screentest_history_phase_number;
ALTER INDEX IF EXISTS idx_screentest_history_group_id_new             RENAME TO idx_screentest_history_group_id;
ALTER INDEX IF EXISTS idx_screentest_history_entity_type_new          RENAME TO idx_screentest_history_entity_type;
ALTER INDEX IF EXISTS idx_screentest_history_event_type_new           RENAME TO idx_screentest_history_event_type;

---- create above / drop below ----

-- Phase 1: restore old single-column indexes while tenant-leading indexes still exist.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_hostname_old
    ON screentest_history(hostname);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_hostname_occurred_at_old
    ON screentest_history(hostname, occurred_at DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_occurred_at_old
    ON screentest_history(occurred_at DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_orchestration_id_old
    ON screentest_history(orchestration_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_hierarchy_old
    ON screentest_history(orchestration_id, phase_number, group_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_run_id_old
    ON screentest_history(run_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_datacenter_node_id_old
    ON screentest_history(datacenter_node_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_phase_name_old
    ON screentest_history(phase_name, hostname, occurred_at DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_phase_number_old
    ON screentest_history(phase_number);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_group_id_old
    ON screentest_history(group_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_entity_type_old
    ON screentest_history(entity_type);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_screentest_history_event_type_old
    ON screentest_history(event_type);

-- Phase 2: drop tenant-leading indexes.
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_hostname;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_hostname_occurred_at;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_occurred_at;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_orchestration_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_hierarchy;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_run_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_datacenter_node_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_phase_name;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_phase_number;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_group_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_entity_type;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_history_event_type;

-- Phase 3: rename restored indexes to canonical names.
ALTER INDEX IF EXISTS idx_screentest_history_hostname_old             RENAME TO idx_screentest_history_hostname;
ALTER INDEX IF EXISTS idx_screentest_history_hostname_occurred_at_old RENAME TO idx_screentest_history_hostname_occurred_at;
ALTER INDEX IF EXISTS idx_screentest_history_occurred_at_old          RENAME TO idx_screentest_history_occurred_at;
ALTER INDEX IF EXISTS idx_screentest_history_orchestration_id_old     RENAME TO idx_screentest_history_orchestration_id;
ALTER INDEX IF EXISTS idx_screentest_history_hierarchy_old            RENAME TO idx_screentest_history_hierarchy;
ALTER INDEX IF EXISTS idx_screentest_history_run_id_old               RENAME TO idx_screentest_history_run_id;
ALTER INDEX IF EXISTS idx_screentest_history_datacenter_node_id_old   RENAME TO idx_screentest_history_datacenter_node_id;
ALTER INDEX IF EXISTS idx_screentest_history_phase_name_old           RENAME TO idx_screentest_history_phase_name;
ALTER INDEX IF EXISTS idx_screentest_history_phase_number_old         RENAME TO idx_screentest_history_phase_number;
ALTER INDEX IF EXISTS idx_screentest_history_group_id_old             RENAME TO idx_screentest_history_group_id;
ALTER INDEX IF EXISTS idx_screentest_history_entity_type_old          RENAME TO idx_screentest_history_entity_type;
ALTER INDEX IF EXISTS idx_screentest_history_event_type_old           RENAME TO idx_screentest_history_event_type;
