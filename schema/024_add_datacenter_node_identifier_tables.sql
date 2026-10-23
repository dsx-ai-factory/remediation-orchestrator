-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

create table datacenter_nodes (
    datacenter_node_id text primary key,
    cluster_id text not null,
    hostname text not null,
    updated_at timestamptz not null default now(),
    unique(cluster_id, hostname)
);

create table datacenter_node_identifiers (
    datacenter_node_id text references datacenter_nodes(datacenter_node_id),
    system_name text not null,
    system_node_id text not null,
    updated_at timestamptz not null default now(),
    primary key (datacenter_node_id, system_name),
    unique(system_name, system_node_id)
);

---- create above / drop below ----

drop table datacenter_node_identifiers;
drop table datacenter_nodes;
