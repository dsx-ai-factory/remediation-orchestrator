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

ALTER TABLE knowledgegraph_facts ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE knowledgegraph_facts ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_kg_facts_tenant_system_key
    ON knowledgegraph_facts (tenant_uuid, system, system_key);

BEGIN;

-- Historical knowledge graph is derived state and existing pre-tenant rows
-- belong to the default tenant for this migration path; do not infer ownership
-- from producer tables here.
UPDATE knowledgegraph_facts
SET tenant_uuid = '00000000-0000-0000-0000-000000000001'
WHERE tenant_uuid IS NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'knowledgegraph_facts_tenant_uuid_not_null'
          AND conrelid = 'knowledgegraph_facts'::regclass
    ) THEN
        ALTER TABLE knowledgegraph_facts
            ADD CONSTRAINT knowledgegraph_facts_tenant_uuid_not_null
            CHECK (tenant_uuid IS NOT NULL) NOT VALID;
    END IF;
END $$;

ALTER TABLE knowledgegraph_facts VALIDATE CONSTRAINT knowledgegraph_facts_tenant_uuid_not_null;
ALTER TABLE knowledgegraph_facts ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE knowledgegraph_facts DROP CONSTRAINT IF EXISTS knowledgegraph_facts_tenant_uuid_not_null;

-- PostgreSQL has no CONCURRENTLY form for ADD CONSTRAINT ... EXCLUDE. This is
-- intentionally blocking while PostgreSQL builds the tenant-aware GiST
-- exclusion constraint.
ALTER TABLE knowledgegraph_facts DROP CONSTRAINT IF EXISTS no_overlapping_ranges;
ALTER TABLE knowledgegraph_facts ADD CONSTRAINT no_overlapping_ranges
EXCLUDE USING GIST (
    tenant_uuid WITH =,
    system WITH =,
    system_key WITH =,
    valid_at WITH &&
) DEFERRABLE INITIALLY DEFERRED;

COMMIT;

ANALYZE public.knowledgegraph_facts;

---- create above / drop below ----

BEGIN;

DROP INDEX IF EXISTS idx_kg_facts_tenant_system_key;

ALTER TABLE knowledgegraph_facts DROP CONSTRAINT IF EXISTS no_overlapping_ranges;
ALTER TABLE knowledgegraph_facts ADD CONSTRAINT no_overlapping_ranges
EXCLUDE USING GIST (
    system WITH =,
    system_key WITH =,
    valid_at WITH &&
) DEFERRABLE INITIALLY DEFERRED;

ALTER TABLE knowledgegraph_facts ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE knowledgegraph_facts DROP COLUMN IF EXISTS tenant_uuid;

COMMIT;
