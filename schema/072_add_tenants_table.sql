-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Tenant status enum
create type tenant_status as enum ('pending', 'validating', 'active', 'failed', 'suspended');

-- Tenants table: represents a tenant in Maestro (datacenter, org, etc.)
create table tenants (
    uuid uuid primary key default gen_random_uuid(),
    id text unique,                                      -- Readable identifier (e.g., "pdx-prod")
    display_name text,                                   -- Human-readable name shown in UI
    cluster_type text,                                   -- For datacenter type: "slurm" or "kubernetes"
    status tenant_status not null default 'pending',     -- Lifecycle status
    active_config_id bigint,                             -- FK to tenant_configs (current active config)
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    created_by text,                                     -- Email of user who created
    deleted_at timestamptz                               -- Soft delete timestamp (NULL = not deleted)
);

create index idx_tenants_status on tenants(status);
create index idx_tenants_id on tenants(id) where id is not null;
create index idx_tenants_deleted_at on tenants(deleted_at);

---- create above / drop below ----

drop table tenants;
drop type tenant_status;