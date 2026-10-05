-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add tenant_uuid to workflow_signals for multitenancy support.
-- PG11+ fast-path: ADD COLUMN with DEFAULT backfills existing rows automatically
-- and prevents concurrent INSERTs from producing NULLs.

ALTER TABLE workflow_signals ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE workflow_signals ALTER COLUMN tenant_uuid SET NOT NULL;

CREATE INDEX IF NOT EXISTS idx_workflow_signals_tenant_kind_attempts
    ON workflow_signals (tenant_uuid, kind, attempts);
CREATE INDEX IF NOT EXISTS idx_workflow_signals_tenant_workflow_run
    ON workflow_signals (tenant_uuid, workflow_id, run_id);

-- Refresh planner statistics after tenant_uuid is added with a fast-path default.
ANALYZE public.workflow_signals;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_workflow_signals_tenant_workflow_run;
DROP INDEX IF EXISTS idx_workflow_signals_tenant_kind_attempts;

ALTER TABLE workflow_signals ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE workflow_signals DROP COLUMN IF EXISTS tenant_uuid;
