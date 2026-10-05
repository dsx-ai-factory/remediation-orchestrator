-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add tenant_uuid column to repl_sessions table for multitenancy support.
-- Also, replace existing unique constraint on (workflow_id, run_id) with that on (tenant_uuid, workflow_id, run_id).
-- NOOP if we have duplicate (workflow_id, run_id) entries across tenants upon rollback.

ALTER TABLE repl_sessions ADD column IF NOT EXISTS tenant_uuid uuid default '00000000-0000-0000-0000-000000000001';
ALTER TABLE repl_sessions ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE repl_sessions ADD CONSTRAINT repl_sessions_tenant_workflow_run_key UNIQUE (tenant_uuid, workflow_id, run_id);
ALTER TABLE repl_sessions DROP CONSTRAINT IF EXISTS repl_sessions_workflow_id_run_id_key;
CREATE INDEX IF NOT EXISTS idx_repl_sessions_tenant_uuid ON repl_sessions(tenant_uuid);

---- create above / drop below ----

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM repl_sessions
        GROUP BY workflow_id, run_id
        HAVING COUNT(*) > 1
    ) THEN
        RAISE NOTICE 'NOOP: keeping tenant-scoped uniqueness because duplicate (workflow_id, run_id) exists across tenants.';
    ELSE
        DROP INDEX IF EXISTS idx_repl_sessions_tenant_uuid;
        ALTER TABLE repl_sessions DROP CONSTRAINT IF EXISTS repl_sessions_tenant_workflow_run_key;
        ALTER TABLE repl_sessions DROP CONSTRAINT IF EXISTS repl_sessions_workflow_id_run_id_key;
        ALTER TABLE repl_sessions ADD CONSTRAINT repl_sessions_workflow_id_run_id_key UNIQUE (workflow_id, run_id);
        ALTER TABLE repl_sessions DROP COLUMN IF EXISTS tenant_uuid;
    END IF;
END
$$;
