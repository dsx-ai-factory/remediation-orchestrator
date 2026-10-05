-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add tenant_uuid to workflows, circuit_breakers, circuit_breaker_events, and script_versions_config.
-- Follows pattern from 089_add_tenant_uuid_to_scripts.sql.

-- 1. workflows: add column, rebuild PK, add index, add compat index
ALTER TABLE workflows ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE workflows ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE workflows DROP CONSTRAINT IF EXISTS workflows_pkey;
ALTER TABLE workflows ADD PRIMARY KEY (script_name, workflow_name, tenant_uuid);
CREATE INDEX IF NOT EXISTS idx_workflows_tenant_uuid ON workflows(tenant_uuid);
-- Backward-compat unique index: allows old code's ON CONFLICT (script_name, workflow_name) to
-- keep working until the Go queries are updated. Drop once multitenant code branch is deployed.
CREATE UNIQUE INDEX IF NOT EXISTS idx_workflows_compat_upsert ON workflows(script_name, workflow_name);

-- 2. circuit_breaker_events: drop FK first (references circuit_breakers old PK)
ALTER TABLE circuit_breaker_events DROP CONSTRAINT IF EXISTS circuit_breaker_events_script_name_workflow_name_fkey;

-- 3. circuit_breakers: add column, rebuild PK, add index
ALTER TABLE circuit_breakers ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE circuit_breakers ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE circuit_breakers DROP CONSTRAINT IF EXISTS circuit_breakers_pkey;
ALTER TABLE circuit_breakers ADD PRIMARY KEY (script_name, workflow_name, tenant_uuid);
CREATE INDEX IF NOT EXISTS idx_circuit_breakers_tenant_uuid ON circuit_breakers(tenant_uuid);

-- 4. circuit_breaker_events: add column, re-add FK referencing new 3-column PK, add index
ALTER TABLE circuit_breaker_events ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE circuit_breaker_events ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE circuit_breaker_events ADD CONSTRAINT circuit_breaker_events_cb_fkey
    FOREIGN KEY (script_name, workflow_name, tenant_uuid)
    REFERENCES circuit_breakers(script_name, workflow_name, tenant_uuid) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS idx_circuit_breaker_events_tenant_uuid ON circuit_breaker_events(tenant_uuid);

-- 5. script_versions_config: add column, backfill from scripts, rebuild unique constraint, add index
ALTER TABLE script_versions_config ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE script_versions_config ALTER COLUMN tenant_uuid SET NOT NULL;

UPDATE script_versions_config svc
SET tenant_uuid = s.tenant_uuid
FROM scripts s
WHERE svc.script_id = s.id
  AND svc.tenant_uuid = '00000000-0000-0000-0000-000000000001'
  AND s.tenant_uuid != '00000000-0000-0000-0000-000000000001';

ALTER TABLE script_versions_config DROP CONSTRAINT IF EXISTS unique_designation;
ALTER TABLE script_versions_config ADD CONSTRAINT unique_designation UNIQUE (script_name, designation, tenant_uuid);
CREATE INDEX IF NOT EXISTS idx_script_versions_config_tenant_uuid ON script_versions_config(tenant_uuid);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_script_versions_config_tenant_uuid;
ALTER TABLE script_versions_config DROP CONSTRAINT IF EXISTS unique_designation;
ALTER TABLE script_versions_config ADD CONSTRAINT unique_designation UNIQUE (script_name, designation);
ALTER TABLE script_versions_config DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE circuit_breaker_events DROP CONSTRAINT IF EXISTS circuit_breaker_events_cb_fkey;
DROP INDEX IF EXISTS idx_circuit_breaker_events_tenant_uuid;
ALTER TABLE circuit_breaker_events DROP COLUMN IF EXISTS tenant_uuid;

DROP INDEX IF EXISTS idx_circuit_breakers_tenant_uuid;
ALTER TABLE circuit_breakers DROP CONSTRAINT IF EXISTS circuit_breakers_pkey;
ALTER TABLE circuit_breakers ADD PRIMARY KEY (script_name, workflow_name);
ALTER TABLE circuit_breakers DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE circuit_breaker_events ADD CONSTRAINT circuit_breaker_events_script_name_workflow_name_fkey
    FOREIGN KEY (script_name, workflow_name) REFERENCES circuit_breakers(script_name, workflow_name) ON DELETE CASCADE;

DROP INDEX IF EXISTS idx_workflows_compat_upsert;
DROP INDEX IF EXISTS idx_workflows_tenant_uuid;
ALTER TABLE workflows DROP CONSTRAINT IF EXISTS workflows_pkey;
ALTER TABLE workflows ADD PRIMARY KEY (script_name, workflow_name);
ALTER TABLE workflows DROP COLUMN IF EXISTS tenant_uuid;
