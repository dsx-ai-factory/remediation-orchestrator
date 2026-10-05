-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add user tracking columns to scripts table
alter table scripts
add column created_by text,
add column archived_by text;

-- Add index for finding scripts by user
create index idx_scripts_created_by on scripts (created_by) where created_by is not null;
create index idx_scripts_archived_by on scripts (archived_by) where archived_by is not null;

---- create above / drop below ----

-- Drop indexes
drop index if exists idx_scripts_created_by;
drop index if exists idx_scripts_archived_by;

-- Drop columns
alter table scripts
drop column if exists created_by,
drop column if exists archived_by;
