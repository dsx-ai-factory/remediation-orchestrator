-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add tenant_uuid to script_workflow_runs table for multitenancy support.
-- PG11+ fast-path: ADD COLUMN with DEFAULT backfills existing rows automatically
-- and prevents concurrent INSERTs from producing NULLs.
--
-- Adds new UNIQUE(tenant_uuid, workflow_id, run_id) alongside the existing
-- UNIQUE(workflow_id, run_id). Old constraint is kept for backward compatibility
-- during rolling deploys. A follow-up migration drops it after all code uses
-- the new constraint.

ALTER TABLE script_workflow_runs ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE script_workflow_runs ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE script_workflow_runs ADD CONSTRAINT script_workflow_runs_tenant_workflow_run_key UNIQUE (tenant_uuid, workflow_id, run_id);

CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_tenant_uuid ON script_workflow_runs(tenant_uuid);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_script_workflow_runs_tenant_uuid;
ALTER TABLE script_workflow_runs DROP CONSTRAINT IF EXISTS script_workflow_runs_tenant_workflow_run_key;
ALTER TABLE script_workflow_runs DROP COLUMN IF EXISTS tenant_uuid;
