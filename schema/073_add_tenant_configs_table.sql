-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Tenant configs table: stores configuration history for each tenant
-- Each save/reconfiguration creates a new version
create table tenant_configs (
    id bigserial primary key,
    tenant_uuid uuid not null references tenants(uuid) on delete cascade,
    config_toml text not null default '',                      -- Full TOML configuration blob
    config_sha text not null,                                  -- SHA256 hash of config_toml for deduplication
    version integer not null default 1,                        -- Incrementing version number per tenant
    created_at timestamptz not null default now(),
    created_by text,                                           -- Email of user who created this version
    change_reason text,                                        -- Optional note explaining the change
    validation_status text not null default 'pending',         -- pending, validating, passed, failed, active, deactivated
    validation_error text,                                     -- Error message if validation failed
    validated_at timestamptz                                   -- When validation completed (pass or fail)
);

create index idx_tenant_configs_tenant_uuid on tenant_configs(tenant_uuid);
create unique index idx_tenant_configs_unique_version on tenant_configs(tenant_uuid, version);
create index idx_tenant_configs_sha on tenant_configs(config_sha);

-- Add foreign key from tenants.active_config_id to tenant_configs.id
alter table tenants
    add constraint fk_tenants_active_config
    foreign key (active_config_id) references tenant_configs(id);

---- create above / drop below ----

alter table tenants drop constraint if exists fk_tenants_active_config;
drop table tenant_configs;
