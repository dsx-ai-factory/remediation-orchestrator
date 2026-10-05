-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
