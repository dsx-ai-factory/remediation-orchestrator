-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Drop cluster_id from screentest_node_locks, rebuild PK as (tenant_uuid, hostname).
-- Add tenant_uuid to screentest_history, drop cluster_id, rebuild PK as (tenant_uuid, id).
--
-- screentest_node_locks.tenant_uuid was added in migration 165 along with a compound FK
-- (tenant_uuid, run_id) → screentest_runs(tenant_uuid, run_id). This migration finishes the
-- job: drops the old (cluster_id, hostname) PK, promotes tenant_uuid into the PK, and removes
-- the now-redundant cluster_id column.
--
-- screentest_history gets the same compound-PK treatment as every other table in the FK graph
-- (migration 165 pattern). cluster_id is dropped; existing rows are backfilled to the default
-- tenant via the column DEFAULT before NOT NULL is enforced.

-- ============================================================
-- screentest_node_locks
-- ============================================================

ALTER TABLE screentest_node_locks DROP CONSTRAINT IF EXISTS screentest_node_locks_pkey;
ALTER TABLE screentest_node_locks ADD PRIMARY KEY (tenant_uuid, hostname);
-- Remove cluster_id now that it is no longer part of the PK.
ALTER TABLE screentest_node_locks DROP COLUMN IF EXISTS cluster_id;

-- ============================================================
-- screentest_history
-- ============================================================

ALTER TABLE screentest_history ADD COLUMN IF NOT EXISTS tenant_uuid uuid
    DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_history ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_history DROP CONSTRAINT IF EXISTS screentest_history_pkey;
ALTER TABLE screentest_history ADD PRIMARY KEY (tenant_uuid, id);
ALTER TABLE screentest_history DROP COLUMN IF EXISTS cluster_id;
DROP INDEX IF EXISTS idx_screentest_history_cluster_id;

---- create above / drop below ----

-- ============================================================
-- screentest_history
-- ============================================================

ALTER TABLE screentest_history DROP CONSTRAINT IF EXISTS screentest_history_pkey;
ALTER TABLE screentest_history ADD PRIMARY KEY (id);
ALTER TABLE screentest_history ADD COLUMN IF NOT EXISTS cluster_id character varying(255) NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_screentest_history_cluster_id ON screentest_history (cluster_id);
ALTER TABLE screentest_history ALTER COLUMN cluster_id DROP DEFAULT;
ALTER TABLE screentest_history ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_history DROP COLUMN IF EXISTS tenant_uuid;

-- ============================================================
-- screentest_node_locks
-- ============================================================

ALTER TABLE screentest_node_locks DROP CONSTRAINT IF EXISTS screentest_node_locks_pkey;
ALTER TABLE screentest_node_locks ADD COLUMN IF NOT EXISTS cluster_id text NOT NULL DEFAULT '';
ALTER TABLE screentest_node_locks ADD PRIMARY KEY (cluster_id, hostname);
ALTER TABLE screentest_node_locks ALTER COLUMN cluster_id DROP DEFAULT;
