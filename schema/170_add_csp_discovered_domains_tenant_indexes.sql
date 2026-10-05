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

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_csp_discovered_domain_snapshots_tenant_time
    ON csp_discovered_domain_snapshots(tenant_uuid, provider, snapshot_time DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_csp_discovered_domains_tenant_active
    ON csp_discovered_domains(tenant_uuid, provider)
    WHERE disappeared_at IS NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_csp_discovered_domains_tenant_available
    ON csp_discovered_domains(tenant_uuid, provider)
    WHERE disappeared_at IS NULL AND host_count > 0 AND in_use_count = 0;

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS csp_discovered_domains_tenant_provider_resource_id_key
    ON csp_discovered_domains(tenant_uuid, provider, resource_id);

-- Keep the legacy (provider, resource_id) uniqueness until all writers use the
-- tenant-scoped conflict target.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1
        FROM pg_constraint
        WHERE conname = 'csp_discovered_domains_tenant_provider_resource_id_key'
          AND conrelid = 'csp_discovered_domains'::regclass
    ) THEN
        ALTER TABLE csp_discovered_domains
            ADD CONSTRAINT csp_discovered_domains_tenant_provider_resource_id_key
            UNIQUE USING INDEX csp_discovered_domains_tenant_provider_resource_id_key;
    END IF;
END $$;

---- create above / drop below ----

ALTER TABLE csp_discovered_domains
    DROP CONSTRAINT IF EXISTS csp_discovered_domains_tenant_provider_resource_id_key;

DROP INDEX IF EXISTS csp_discovered_domains_tenant_provider_resource_id_key;
DROP INDEX IF EXISTS idx_csp_discovered_domains_tenant_available;
DROP INDEX IF EXISTS idx_csp_discovered_domains_tenant_active;
DROP INDEX IF EXISTS idx_csp_discovered_domain_snapshots_tenant_time;
