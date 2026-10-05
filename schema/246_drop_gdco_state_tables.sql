-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Generic KV collections are authoritative after the workflow cutover. Remove
-- the now-inert compatibility mirrors and their legacy source tables.
DROP TRIGGER gdco_synced_status_to_kv ON gdco_synced_status;
DROP FUNCTION gdco_synced_status_to_kv();
DROP TRIGGER gdco_device_tracking_to_kv ON gdco_device_tracking;
DROP FUNCTION gdco_device_tracking_to_kv();

DROP TABLE gdco_synced_status;
DROP TABLE gdco_device_tracking;

---- create above / drop below ----

-- Reconstruct legacy state from the authoritative KV collections on rollback.
CREATE TABLE gdco_synced_status (
    jira_key TEXT PRIMARY KEY,
    status TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE gdco_device_tracking (
    jira_key TEXT NOT NULL,
    hostname TEXT NOT NULL,
    gdco_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (jira_key, hostname)
);

INSERT INTO gdco_synced_status (jira_key, status, updated_at)
SELECT key, value #>> '{}', updated_at
FROM kv_stores
WHERE tenant_uuid = '00000000-0000-0000-0000-000000000001'
  AND collection = 'gdco_synced_status';

INSERT INTO gdco_device_tracking (jira_key, hostname, gdco_id, created_at)
SELECT
    LEFT(key, strpos(key, '/') - 1),
    SUBSTR(key, strpos(key, '/') + 1),
    value #>> '{}',
    created_at
FROM kv_stores
WHERE tenant_uuid = '00000000-0000-0000-0000-000000000001'
  AND collection = 'gdco_device_tracking';

CREATE FUNCTION gdco_synced_status_to_kv()
RETURNS TRIGGER AS $$
BEGIN
    INSERT INTO kv_stores (tenant_uuid, collection, key, value, updated_at)
    VALUES (
        '00000000-0000-0000-0000-000000000001',
        'gdco_synced_status',
        NEW.jira_key,
        to_jsonb(NEW.status),
        now()
    )
    ON CONFLICT (tenant_uuid, collection, key)
    DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at;
    RETURN NEW;
END;
$$ LANGUAGE 'plpgsql';

CREATE TRIGGER gdco_synced_status_to_kv
    AFTER INSERT OR UPDATE ON gdco_synced_status
    FOR EACH ROW
    EXECUTE FUNCTION gdco_synced_status_to_kv();

CREATE FUNCTION gdco_device_tracking_to_kv()
RETURNS TRIGGER AS $$
BEGIN
    INSERT INTO kv_stores (tenant_uuid, collection, key, value, updated_at)
    VALUES (
        '00000000-0000-0000-0000-000000000001',
        'gdco_device_tracking',
        NEW.jira_key || '/' || NEW.hostname,
        to_jsonb(NEW.gdco_id),
        now()
    )
    ON CONFLICT (tenant_uuid, collection, key)
    DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at;
    RETURN NEW;
END;
$$ LANGUAGE 'plpgsql';

CREATE TRIGGER gdco_device_tracking_to_kv
    AFTER INSERT OR UPDATE ON gdco_device_tracking
    FOR EACH ROW
    EXECUTE FUNCTION gdco_device_tracking_to_kv();
