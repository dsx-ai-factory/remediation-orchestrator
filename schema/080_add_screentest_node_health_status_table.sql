-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Create tables for screentest node health status tracking

DO $$
BEGIN
    if not exists (select 1 from pg_type where typname = 'screentest_node_health_history_enum') then
        create type screentest_node_health_history_enum as enum ('passed', 'failed', 'reset');
    end if;

    if not exists (select 1 from pg_type where typname = 'screentest_node_health_processed_source_enum') then
        create type screentest_node_health_processed_source_enum as enum ('reset', 'api');
    end if;
END 
$$;

-- Table to record events for node health status history
create table if not exists screentest_node_health_history(
    id bigserial primary key,
    datacenter_node_id text not null,
    health screentest_node_health_history_enum not null,
    reason text,
    occurred_at timestamptz not null default now()
);

create index if not exists screentest_node_health_history_occurred_at_idx on screentest_node_health_history (occurred_at);

-- Table to record the current health status of a node
create table if not exists screentest_node_health(
    datacenter_node_id text primary key,
    screentest_node_health_history_id bigint,
    is_node_healthy boolean not null,
    occurred_at timestamptz not null,
    fetched_at timestamptz not null default now(),
    processed_at timestamptz,
    processed_source screentest_node_health_processed_source_enum not null default 'api'
);

create index if not exists screentest_node_health_occurred_at_idx on screentest_node_health (occurred_at);

---- create above / drop below ----

drop table if exists screentest_node_health;
drop table if exists screentest_node_health_history;
drop type if exists screentest_node_health_history_enum;
drop type if exists screentest_node_health_processed_source_enum;
