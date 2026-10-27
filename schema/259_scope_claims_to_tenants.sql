-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Claim pools belong to one tenant, so tenants that pick the same pool name
-- never share a limit or a durable reservation. PostgreSQL stores the constant
-- default as metadata, so existing rows become default-owned without a rewrite.

ALTER TABLE allocations
    ADD COLUMN tenant_uuid uuid NOT NULL
        DEFAULT '00000000-0000-0000-0000-000000000001';

ALTER TABLE durable_claims
    ADD COLUMN tenant_uuid uuid NOT NULL
        DEFAULT '00000000-0000-0000-0000-000000000001',
    DROP CONSTRAINT durable_claims_pool_name_key,
    ADD CONSTRAINT durable_claims_tenant_uuid_pool_name_key UNIQUE (tenant_uuid, pool_name);

---- create above / drop below ----

ALTER TABLE durable_claims
    DROP CONSTRAINT durable_claims_tenant_uuid_pool_name_key,
    DROP COLUMN tenant_uuid,
    ADD CONSTRAINT durable_claims_pool_name_key UNIQUE (pool_name);

ALTER TABLE allocations
    DROP COLUMN tenant_uuid;
