-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add requested_by column to screentest_runs table
alter table screentest_runs
add column if not exists requested_by citext not null default 'unknown-user';

---- create above / drop below ----

-- Drop requested_by column
alter table screentest_runs
drop column if exists requested_by;
