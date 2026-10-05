-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
