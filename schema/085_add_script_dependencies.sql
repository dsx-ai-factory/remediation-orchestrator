-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

create table if not exists script_dependencies(
  dependent_script_id uuid not null references scripts(id) on delete cascade,
  dependency_script_name text not null,

  created_at timestamptz not null default now(),
  created_by text,

  primary key (dependent_script_id, dependency_script_name),
  constraint no_self_dependency check (dependency_script_name <> ''),
  constraint dependency_script_name_has_extension check (dependency_script_name like '%.star')
);

create index if not exists idx_script_dependencies_dependency_name on script_dependencies (dependency_script_name);

---- create above / drop below ----

drop index if exists idx_script_dependencies_dependency_name;
drop table if exists script_dependencies;
