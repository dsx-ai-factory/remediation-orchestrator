-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Preserve each tenant's current flag value while normalizing system-owned metadata.
UPDATE boolean_feature_flags
SET is_system = true,
    description = 'Pauses SSH commands on all nodes in the system.'
WHERE flag_name = 'maintenance_mode'
  AND deleted_at IS NULL
  AND (
      is_system IS DISTINCT FROM true
      OR description IS DISTINCT FROM 'Pauses SSH commands on all nodes in the system.'
  );

INSERT INTO boolean_feature_flags (tenant_uuid, flag_name, flag_value, updated_by, is_system, description)
SELECT t.uuid, 'maintenance_mode', false, 'system', true, 'Pauses SSH commands on all nodes in the system.'
FROM tenants t
WHERE t.deleted_at IS NULL
AND NOT EXISTS (
    SELECT 1
    FROM boolean_feature_flags f
    WHERE f.tenant_uuid = t.uuid
      AND f.flag_name = 'maintenance_mode'
      AND f.deleted_at IS NULL
);

CREATE OR REPLACE FUNCTION initialize_tenant_system_feature_flags()
RETURNS TRIGGER AS $$
BEGIN
    INSERT INTO boolean_feature_flags (tenant_uuid, flag_name, flag_value, updated_by, is_system, description)
    VALUES (NEW.uuid, 'maintenance_mode', false, 'system', true, 'Pauses SSH commands on all nodes in the system.')
    ON CONFLICT (tenant_uuid, flag_name) WHERE deleted_at IS NULL DO NOTHING;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER initialize_tenant_system_feature_flags
    AFTER INSERT ON tenants
    FOR EACH ROW
    EXECUTE FUNCTION initialize_tenant_system_feature_flags();

---- create above / drop below ----

DROP TRIGGER IF EXISTS initialize_tenant_system_feature_flags ON tenants;
DROP FUNCTION IF EXISTS initialize_tenant_system_feature_flags();
