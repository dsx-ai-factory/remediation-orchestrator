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

-- An empty rack name keeps every existing notification at its historical domain
-- scope. New producers set rack_name only when the notification belongs to one
-- rack, while domain_name continues to identify its parent topology scope.
ALTER TABLE screentest_pipeline_notification_state
    ADD COLUMN IF NOT EXISTS rack_name TEXT NOT NULL DEFAULT '';

ALTER TABLE screentest_pipeline_notification_state
    DROP CONSTRAINT IF EXISTS chk_screentest_pipeline_notification_state_rack_parent,
    ADD CONSTRAINT chk_screentest_pipeline_notification_state_rack_parent
        CHECK (rack_name = '' OR domain_name <> '');

-- A temporary name lets a retry discard an invalid concurrent index build.
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_topology_scope_new;
CREATE INDEX CONCURRENTLY idx_screentest_pipeline_notification_state_topology_scope_new
    ON screentest_pipeline_notification_state (tenant_uuid, domain_name, rack_name);
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_topology_scope;
ALTER INDEX idx_screentest_pipeline_notification_state_topology_scope_new
    RENAME TO idx_screentest_pipeline_notification_state_topology_scope;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_domain;

---- create above / drop below ----

---- tern: disable-tx ----

-- Restore the narrower index expected by the schema before this migration.
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_domain_new;
CREATE INDEX CONCURRENTLY idx_screentest_pipeline_notification_state_domain_new
    ON screentest_pipeline_notification_state (tenant_uuid, domain_name);
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_domain;
ALTER INDEX idx_screentest_pipeline_notification_state_domain_new
    RENAME TO idx_screentest_pipeline_notification_state_domain;

DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_topology_scope;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_topology_scope_new;

ALTER TABLE screentest_pipeline_notification_state
    DROP CONSTRAINT IF EXISTS chk_screentest_pipeline_notification_state_rack_parent,
    DROP COLUMN IF EXISTS rack_name;
