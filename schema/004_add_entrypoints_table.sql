-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- UNUSED
-- Replaced by entrypoints_table in 008_add_entrypoints.sql.

create table entrypoints(
    id text primary key,
    script text not null,
    workflow text not null,
    entrypoint_type text not null,
    args jsonb,
    opts jsonb
);

---- create above / drop below ----

drop table entrypoints;
