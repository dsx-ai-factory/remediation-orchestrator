-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Migrate GDCO sync state into the generic kv_stores table so forge-dev can read it from
-- the kv module after cutover. Collections/keys match gdco_lib_client.star.
--
-- Cutover is a rolling deploy: for a period, old-code pods still write the
-- gdco_synced_status / gdco_device_tracking tables while new-code pods read
-- kv_stores. A one-time copy would lose any write an old pod makes after the copy
-- runs, which for device tracking means a duplicate GDCO ticket on the next run.
-- So this does two things:
--   1. Replicate: install AFTER INSERT/UPDATE triggers before the backfill. The
--      trigger DDL locks each source table through commit, closing the window
--      where an old-code write could otherwise land between copy and trigger.
--   2. Backfill: copy every existing row into kv_stores now.
--   3. Continue replicating: mirror each ongoing old-code write into kv_stores,
--      covering the rollout window. Once every old-code pod
--      is drained no writer targets the gdco tables, so the triggers go inert.
-- The triggers and their functions (and the gdco tables) are dropped in DCA-9097
-- with the gdco module. Mirroring is last-writer-wins on (collection, key); for
-- device tracking the (jira_key, hostname) -> gdco_id mapping is stable so this is
-- idempotent, and a briefly-stale sync status self-corrects on the next sync.

CREATE OR REPLACE FUNCTION gdco_synced_status_to_kv()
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

CREATE OR REPLACE FUNCTION gdco_device_tracking_to_kv()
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

INSERT INTO kv_stores (tenant_uuid, collection, key, value, updated_at)
SELECT
    '00000000-0000-0000-0000-000000000001',
    'gdco_synced_status',
    jira_key,
    to_jsonb(status),
    updated_at
FROM gdco_synced_status
ON CONFLICT (tenant_uuid, collection, key)
DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at;

INSERT INTO kv_stores (tenant_uuid, collection, key, value, updated_at)
SELECT
    '00000000-0000-0000-0000-000000000001',
    'gdco_device_tracking',
    jira_key || '/' || hostname,
    to_jsonb(gdco_id),
    created_at
FROM gdco_device_tracking
ON CONFLICT (tenant_uuid, collection, key)
DO UPDATE SET value = EXCLUDED.value, updated_at = now();

---- create above / drop below ----

-- Drop only the replication machinery; never delete kv rows, which forge-dev
-- owns after cutover. The source gdco tables are untouched, so nothing is lost.
DROP TRIGGER IF EXISTS gdco_synced_status_to_kv ON gdco_synced_status;
DROP FUNCTION IF EXISTS gdco_synced_status_to_kv();
DROP TRIGGER IF EXISTS gdco_device_tracking_to_kv ON gdco_device_tracking;
DROP FUNCTION IF EXISTS gdco_device_tracking_to_kv();
