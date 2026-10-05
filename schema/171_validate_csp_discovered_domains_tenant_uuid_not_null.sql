-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

UPDATE csp_discovered_domain_snapshots
SET tenant_uuid = '00000000-0000-0000-0000-000000000001'
WHERE tenant_uuid IS NULL;

UPDATE csp_discovered_domains
SET tenant_uuid = '00000000-0000-0000-0000-000000000001'
WHERE tenant_uuid IS NULL;

ALTER TABLE csp_discovered_domain_snapshots
    VALIDATE CONSTRAINT csp_discovered_domain_snapshots_tenant_uuid_not_null;
ALTER TABLE csp_discovered_domains
    VALIDATE CONSTRAINT csp_discovered_domains_tenant_uuid_not_null;

ALTER TABLE csp_discovered_domain_snapshots ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE csp_discovered_domains ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE csp_discovered_domain_snapshots DROP CONSTRAINT IF EXISTS csp_discovered_domain_snapshots_tenant_uuid_not_null;
ALTER TABLE csp_discovered_domains DROP CONSTRAINT IF EXISTS csp_discovered_domains_tenant_uuid_not_null;

---- create above / drop below ----

ALTER TABLE csp_discovered_domain_snapshots ALTER COLUMN tenant_uuid DROP NOT NULL;
ALTER TABLE csp_discovered_domains ALTER COLUMN tenant_uuid DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'csp_discovered_domain_snapshots_tenant_uuid_not_null'
          AND conrelid = 'csp_discovered_domain_snapshots'::regclass
    ) THEN
        ALTER TABLE csp_discovered_domain_snapshots
            ADD CONSTRAINT csp_discovered_domain_snapshots_tenant_uuid_not_null
            CHECK (tenant_uuid IS NOT NULL) NOT VALID;
    END IF;

    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'csp_discovered_domains_tenant_uuid_not_null'
          AND conrelid = 'csp_discovered_domains'::regclass
    ) THEN
        ALTER TABLE csp_discovered_domains
            ADD CONSTRAINT csp_discovered_domains_tenant_uuid_not_null
            CHECK (tenant_uuid IS NOT NULL) NOT VALID;
    END IF;
END $$;
