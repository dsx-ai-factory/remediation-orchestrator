-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
