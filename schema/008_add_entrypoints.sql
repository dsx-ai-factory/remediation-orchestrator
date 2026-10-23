-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- This is going to replace the "entrypoints" table eventually.
create table entrypoints_table(
    id uuid primary key default gen_random_uuid(),
    entrypoint_type text not null,
    script_id uuid not null references scripts(id),
    unique (entrypoint_type, script_id)
);

---- create above / drop below ----

drop table entrypoints_table;
