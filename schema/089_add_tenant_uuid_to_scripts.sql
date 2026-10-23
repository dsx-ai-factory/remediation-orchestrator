-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add tenant_uuid to scripts table for multitenancy support.
-- PG11+ fast-path: ADD COLUMN with DEFAULT backfills existing rows automatically
-- and prevents concurrent INSERTs from producing NULLs.

alter table scripts add column if not exists tenant_uuid uuid default '00000000-0000-0000-0000-000000000001';
alter table scripts alter column tenant_uuid set not null;

alter table scripts drop constraint if exists scripts_tenant_uuid_name_contents_sha256_key;

create index if not exists idx_scripts_tenant_uuid on scripts(tenant_uuid);

---- create above / drop below ----

drop index if exists idx_scripts_tenant_uuid;

alter table scripts alter column tenant_uuid drop default;
alter table scripts drop column tenant_uuid;
