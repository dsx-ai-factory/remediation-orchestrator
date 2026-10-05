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

-- Add tenant_uuid to temporal_runs for multitenancy support.
--
-- temporal_runs takes a row per workflow start and is continuously trimmed by
-- the retention sweep, so a minutes-long ACCESS EXCLUSIVE lock here pages
-- on-call. Split into online-safe steps:
--   1. Fast-path ADD COLUMN with DEFAULT  -- metadata only, no row rewrite (PG11+).
--   2. CREATE [UNIQUE] INDEX CONCURRENTLY -- long, but only blocks individual
--                                            conflicting rows, never the table.
--   3. ADD CONSTRAINT ... USING INDEX     -- promotes the concurrent unique
--                                            index into a real constraint;
--                                            fast metadata operation.
--
-- SET NOT NULL is intentionally deferred. A bare SET NOT NULL would still
-- require ACCESS EXCLUSIVE + full scan; the column default plus the
-- ResolveUUIDFromContextWithDefault fallback in InsertTemporalWorkflowRun mean
-- no INSERT path can produce NULL. A follow-up migration can flip the column
-- via the CHECK NOT VALID + VALIDATE + SET NOT NULL pattern once we've
-- confirmed that in production.
--
-- The existing PRIMARY KEY(workflow_id, run_id) is kept for backward
-- compatibility during rolling deploys; a follow-up drops it after all
-- writers target the new constraint.

ALTER TABLE temporal_runs ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS temporal_runs_tenant_workflow_run_key
    ON temporal_runs(tenant_uuid, workflow_id, run_id);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_temporal_runs_tenant_uuid
    ON temporal_runs(tenant_uuid);

-- ADD CONSTRAINT does not support IF NOT EXISTS; wrap in a DO block so the
-- migration is rerunnable if a later step (or an operator) drops it.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'temporal_runs_tenant_workflow_run_key'
          AND conrelid = 'temporal_runs'::regclass
    ) THEN
        ALTER TABLE temporal_runs
            ADD CONSTRAINT temporal_runs_tenant_workflow_run_key
            UNIQUE USING INDEX temporal_runs_tenant_workflow_run_key;
    END IF;
END $$;

---- create above / drop below ----

ALTER TABLE temporal_runs DROP CONSTRAINT IF EXISTS temporal_runs_tenant_workflow_run_key;
DROP INDEX IF EXISTS temporal_runs_tenant_workflow_run_key;
DROP INDEX IF EXISTS idx_temporal_runs_tenant_uuid;
ALTER TABLE temporal_runs DROP COLUMN IF EXISTS tenant_uuid;
