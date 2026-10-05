-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

alter table script_dependencies
  add column dependency_script_id uuid references scripts(id) on delete restrict;

create index if not exists idx_script_dependencies_dependency_id
  on script_dependencies (dependency_script_id);

---- create above / drop below ----

drop index if exists idx_script_dependencies_dependency_id;

alter table script_dependencies
  drop column if exists dependency_script_id;
