-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

create table script_releases (
    id uuid primary key default gen_random_uuid(),
    tenant_uuid uuid not null references tenants(uuid),
    generation bigint not null check (generation > 0),
    bundle_digest bytea not null check (octet_length(bundle_digest) = 32),
    script_runtime_digest bytea not null check (octet_length(script_runtime_digest) = 32),
    manifest jsonb not null check (jsonb_typeof(manifest) = 'object'),
    actor_issuer text not null check (btrim(actor_issuer) <> ''),
    actor_subject text not null check (btrim(actor_subject) <> ''),
    origin jsonb not null default '{}'::jsonb check (jsonb_typeof(origin) = 'object'),
    copied_from_release_id uuid,
    created_at timestamptz not null default now(),
    unique (tenant_uuid, id),
    unique (tenant_uuid, generation),
    unique (tenant_uuid, generation, id),
    foreign key (tenant_uuid, copied_from_release_id)
        references script_releases(tenant_uuid, id)
);

alter table tenants
    add column script_generation bigint not null default 0
        check (script_generation >= 0),
    add column active_script_release_id uuid,
    add constraint tenants_active_script_release_fk
        foreign key (uuid, script_generation, active_script_release_id)
        references script_releases(tenant_uuid, generation, id);

alter table scripts
    add column script_release_id uuid,
    add constraint scripts_script_release_fk
        foreign key (tenant_uuid, script_release_id)
        references script_releases(tenant_uuid, id);

create unique index scripts_release_logical_name_key
    on scripts (tenant_uuid, script_release_id, name)
    where script_release_id is not null;

---- create above / drop below ----

do $$
begin
    if exists (select 1 from script_releases) then
        raise exception 'cannot remove script release storage after a release exists'
            using errcode = '55000';
    end if;
end;
$$;

drop index scripts_release_logical_name_key;

alter table scripts
    drop constraint scripts_script_release_fk,
    drop column script_release_id;

alter table tenants
    drop constraint tenants_active_script_release_fk,
    drop column active_script_release_id,
    drop column script_generation;

drop table script_releases;
