-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table script_dependencies
  add column dependency_script_id uuid references scripts(id) on delete restrict;

create index if not exists idx_script_dependencies_dependency_id
  on script_dependencies (dependency_script_id);

---- create above / drop below ----

drop index if exists idx_script_dependencies_dependency_id;

alter table script_dependencies
  drop column if exists dependency_script_id;
