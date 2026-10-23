-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Drop the legacy UNIQUE(provider, resource_id) constraint now that all store
-- writers use UNIQUE(tenant_uuid, provider, resource_id) from migration 170.

ALTER TABLE csp_discovered_domains
    DROP CONSTRAINT IF EXISTS csp_discovered_domains_provider_resource_id_key;

---- create above / drop below ----

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM csp_discovered_domains
        GROUP BY provider, resource_id
        HAVING COUNT(*) > 1
    ) THEN
        RAISE NOTICE 'NOOP: keeping tenant-scoped uniqueness because duplicate (provider, resource_id) exists across tenants.';
    ELSE
        ALTER TABLE csp_discovered_domains
            ADD CONSTRAINT csp_discovered_domains_provider_resource_id_key
            UNIQUE (provider, resource_id);
    END IF;
END
$$;
