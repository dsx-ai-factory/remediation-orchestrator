-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Tenant reads consistently exclude deleted rows, so identifier ownership
-- should follow the same lifecycle boundary. The table-level constraint and
-- its redundant lookup index are replaced atomically while ALTER TABLE holds
-- the table lock.
drop index idx_tenants_id;

alter table tenants
    drop constraint tenants_id_key;

create unique index idx_tenants_id
    on tenants (id)
    where id is not null and deleted_at is null;

---- create above / drop below ----

drop index idx_tenants_id;

-- Rollback intentionally fails when an identifier has been reused because
-- that state cannot be represented by the original global constraint. The
-- migration transaction then restores the partial unique index above.
alter table tenants
    add constraint tenants_id_key unique (id);

create index idx_tenants_id
    on tenants (id)
    where id is not null;
