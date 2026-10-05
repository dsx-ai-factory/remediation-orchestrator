-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

do $$
begin
    if exists (
        select 1
        from tenants
        where active_script_release_id is not null
    ) then
        raise exception
            'active script view must be installed before release activation'
            using errcode = '55000';
    end if;
end;
$$;

create view tenant_visible_scripts as
with latest_legacy as (
    select distinct on (script.tenant_uuid, script.name)
        script.*
    from scripts script
    where script.script_release_id is null
      and script.archived_at is null
    order by
        script.tenant_uuid,
        script.name,
        script.created_at desc,
        script.id desc
)
select script.*
from latest_legacy script
join tenants tenant on tenant.uuid = script.tenant_uuid
where tenant.active_script_release_id is null
  and tenant.deleted_at is null

union all

select script.*
from tenants tenant
join scripts script
  on script.tenant_uuid = tenant.uuid
 and script.script_release_id = tenant.active_script_release_id
where tenant.active_script_release_id is not null
  and tenant.deleted_at is null
  and script.archived_at is null;

---- create above / drop below ----

do $$
begin
    if exists (select 1 from script_releases) then
        raise exception
            'script releases must be removed before dropping the active script view'
            using errcode = '55000';
    end if;
end;
$$;

drop view tenant_visible_scripts;
