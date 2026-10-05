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

-- Explicit ownership avoids relying on an untyped tag convention when the UI
-- associates notification state with a domain.
ALTER TABLE screentest_pipeline_notification_state
    ADD COLUMN IF NOT EXISTS domain_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'NEEDS_ACTION',
    ADD COLUMN IF NOT EXISTS phase TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS test_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS action TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS workflow_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS state_changed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ADD COLUMN IF NOT EXISTS dismissed_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS dismissed_by TEXT,
    ADD COLUMN IF NOT EXISTS cleared_at TIMESTAMPTZ;

UPDATE screentest_pipeline_notification_state
SET state_changed_at = updated_at,
    cleared_at = CASE
        WHEN CARDINALITY(node_hostnames) = 0 THEN updated_at
        ELSE NULL
    END;

-- A temporary name lets a retry discard an invalid concurrent index build.
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_domain_new;
CREATE INDEX CONCURRENTLY idx_screentest_pipeline_notification_state_domain_new
    ON screentest_pipeline_notification_state (tenant_uuid, domain_name);
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_domain;
ALTER INDEX idx_screentest_pipeline_notification_state_domain_new
    RENAME TO idx_screentest_pipeline_notification_state_domain;

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_domain;
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_notification_state_domain_new;

ALTER TABLE screentest_pipeline_notification_state
    DROP COLUMN IF EXISTS cleared_at,
    DROP COLUMN IF EXISTS dismissed_by,
    DROP COLUMN IF EXISTS dismissed_at,
    DROP COLUMN IF EXISTS state_changed_at,
    DROP COLUMN IF EXISTS workflow_id,
    DROP COLUMN IF EXISTS action,
    DROP COLUMN IF EXISTS reason,
    DROP COLUMN IF EXISTS test_name,
    DROP COLUMN IF EXISTS phase,
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS domain_name;
