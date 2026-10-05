-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Tenant-scope screentest_dynamic_thresholds: compound PK (tenant_uuid, id) and
-- widen idx_threshold_active_lookup to lead with tenant_uuid so "one active row
-- per (test_name, metric_name, hardware_config, software_config)" is per-tenant.
-- tenant_uuid is NOT NULL, composing with the existing NULLS NOT DISTINCT on the
-- nullable hw/sw columns. Compound-PK pattern per 125_add_tenant_uuid_to_noderegistry.sql.

ALTER TABLE screentest_dynamic_thresholds ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_dynamic_thresholds ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE screentest_dynamic_thresholds DROP CONSTRAINT IF EXISTS screentest_dynamic_thresholds_pkey;
ALTER TABLE screentest_dynamic_thresholds ADD PRIMARY KEY (tenant_uuid, id);

-- Secondary perf indexes (idx_threshold_hardware/test_name/expires/generated_at)
-- are left as-is; the active-lookup unique serves the tenant-scoped read.
DROP INDEX IF EXISTS idx_threshold_active_lookup;
CREATE UNIQUE INDEX idx_threshold_active_lookup
    ON screentest_dynamic_thresholds(tenant_uuid, test_name, metric_name, hardware_config, software_config)
    NULLS NOT DISTINCT
    WHERE active = TRUE;

---- create above / drop below ----

-- Restoring the tenant-blind unique aborts (and, since tern runs the migration
-- in a transaction, rolls back atomically) if two tenants hold an active row for
-- the same (test, metric, hw, sw) key. No multi-tenant data exists pre-GA.
DROP INDEX IF EXISTS idx_threshold_active_lookup;
CREATE UNIQUE INDEX idx_threshold_active_lookup
    ON screentest_dynamic_thresholds(test_name, metric_name, hardware_config, software_config)
    NULLS NOT DISTINCT
    WHERE active = TRUE;

ALTER TABLE screentest_dynamic_thresholds DROP CONSTRAINT IF EXISTS screentest_dynamic_thresholds_pkey;
ALTER TABLE screentest_dynamic_thresholds ADD PRIMARY KEY (id);

ALTER TABLE screentest_dynamic_thresholds ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_dynamic_thresholds DROP COLUMN IF EXISTS tenant_uuid;
