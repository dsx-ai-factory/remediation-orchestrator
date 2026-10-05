-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add tenant_uuid to CSP discovered domains so shared discovery state can be
-- scoped per tenant while existing rows remain owned by the default tenant.
-- PG11+ fast-path: ADD COLUMN with DEFAULT exposes the default for existing
-- rows without a table rewrite. The NOT VALID checks reject explicit NULLs
-- until the later migration promotes the columns to NOT NULL.

ALTER TABLE csp_discovered_domain_snapshots ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE csp_discovered_domains ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';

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

---- create above / drop below ----

ALTER TABLE csp_discovered_domains DROP CONSTRAINT IF EXISTS csp_discovered_domains_tenant_uuid_not_null;
ALTER TABLE csp_discovered_domain_snapshots DROP CONSTRAINT IF EXISTS csp_discovered_domain_snapshots_tenant_uuid_not_null;

ALTER TABLE csp_discovered_domains ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE csp_discovered_domains DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE csp_discovered_domain_snapshots ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE csp_discovered_domain_snapshots DROP COLUMN IF EXISTS tenant_uuid;
