-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add tenant_uuid to boolean_feature_flags for multitenancy support and tenant-scope ctive flag names.

ALTER TABLE boolean_feature_flags ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE boolean_feature_flags ALTER COLUMN tenant_uuid SET NOT NULL;

CREATE INDEX IF NOT EXISTS idx_boolean_feature_flags_tenant_uuid ON boolean_feature_flags(tenant_uuid);

-- Replace partial unique key (flag_name) with (tenant_uuid, flag_name).
-- flag_name is no longer partially unique within the table, but it is for each tenant (tenant_uuid).
CREATE UNIQUE INDEX IF NOT EXISTS boolean_feature_flags_tenant_uuid_flag_name_unique ON boolean_feature_flags(tenant_uuid, flag_name) WHERE deleted_at IS NULL;
ALTER TABLE boolean_feature_flags DROP CONSTRAINT IF EXISTS boolean_feature_flags_flag_name_unique;
DROP INDEX IF EXISTS boolean_feature_flags_flag_name_unique;

---- create above / drop below ----

CREATE UNIQUE INDEX IF NOT EXISTS boolean_feature_flags_flag_name_unique ON boolean_feature_flags(flag_name) WHERE deleted_at IS NULL;
DROP INDEX IF EXISTS boolean_feature_flags_tenant_uuid_flag_name_unique;
DROP INDEX IF EXISTS idx_boolean_feature_flags_tenant_uuid;

ALTER TABLE boolean_feature_flags ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS tenant_uuid;
