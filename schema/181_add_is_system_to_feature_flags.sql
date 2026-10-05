-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE boolean_feature_flags ADD COLUMN IF NOT EXISTS is_system BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE boolean_feature_flags ADD COLUMN IF NOT EXISTS description TEXT NOT NULL DEFAULT '';

-- Mark any existing maintenance_mode rows as system flags
UPDATE boolean_feature_flags
SET is_system = TRUE, description = 'Pauses SSH commands on all nodes in the system.'
WHERE flag_name = 'maintenance_mode' AND deleted_at IS NULL;

-- Insert maintenance_mode for all tenants that don't already have it.
-- The second INSERT covers the default tenant on fresh installs and test DBs
-- where the tenants table is empty (Maestro startup hasn't run yet).
INSERT INTO boolean_feature_flags (tenant_uuid, flag_name, flag_value, updated_by, is_system, description)
SELECT t.uuid, 'maintenance_mode', false, 'system', true, 'Pauses SSH commands on all nodes in the system.'
FROM tenants t
WHERE t.deleted_at IS NULL
AND NOT EXISTS (
    SELECT 1 FROM boolean_feature_flags f
    WHERE f.tenant_uuid = t.uuid AND f.flag_name = 'maintenance_mode' AND f.deleted_at IS NULL
);

INSERT INTO boolean_feature_flags (tenant_uuid, flag_name, flag_value, updated_by, is_system, description)
VALUES ('00000000-0000-0000-0000-000000000001', 'maintenance_mode', false, 'system', true, 'Pauses SSH commands on all nodes in the system.')
ON CONFLICT DO NOTHING;


---- create above / drop below ----

ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS is_system;
ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS description;
