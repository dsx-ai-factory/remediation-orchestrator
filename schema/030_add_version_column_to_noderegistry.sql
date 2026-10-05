-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- The target schema is:
-- maestro=# \d datacenter_nodes;
--                         Table "public.datacenter_nodes"
--        Column       |           Type           | Collation | Nullable | Default 
-- --------------------+--------------------------+-----------+----------+---------
--  datacenter_node_id | text                     |           | not null | 
--  cluster_id         | text                     |           | not null | 
--  hostname           | text                     |           | not null | 
--  updated_at         | timestamp with time zone |           | not null | now()
--  version            | integer                  |           | not null | 0
-- Indexes:
--     "datacenter_nodes_pkey" PRIMARY KEY, btree (datacenter_node_id, version)
--     "datacenter_nodes_cluster_id_hostname_version_key" UNIQUE CONSTRAINT, btree (cluster_id, hostname, version)

-- maestro=# \d datacenter_node_identifiers;
--                    Table "public.datacenter_node_identifiers"
--        Column       |           Type           | Collation | Nullable | Default 
-- --------------------+--------------------------+-----------+----------+---------
--  datacenter_node_id | text                     |           | not null | 
--  system_name        | text                     |           | not null | 
--  system_node_id     | text                     |           | not null | 
--  updated_at         | timestamp with time zone |           | not null | now()
--  version            | integer                  |           | not null | 0
-- Indexes:
--     "datacenter_node_identifiers_pkey" PRIMARY KEY, btree (datacenter_node_id, system_name, version)

-- Add version column and update constraints for datacenter_nodes
alter table datacenter_nodes add column version int not null default 0;

-- Drop foreign key constraint before modifying primary keys
alter table datacenter_node_identifiers drop constraint datacenter_node_identifiers_datacenter_node_id_fkey;

-- Drop existing constraints on datacenter_nodes
alter table datacenter_nodes drop constraint datacenter_nodes_pkey;
alter table datacenter_nodes drop constraint datacenter_nodes_cluster_id_hostname_key;

-- Add new primary key and unique constraint for datacenter_nodes
alter table datacenter_nodes add primary key (datacenter_node_id, version);
alter table datacenter_nodes add constraint datacenter_nodes_cluster_id_hostname_version_key unique (cluster_id, hostname, version);

-- Add version column and update constraints for datacenter_node_identifiers
alter table datacenter_node_identifiers add column version int not null default 0;
alter table datacenter_node_identifiers drop constraint datacenter_node_identifiers_pkey;
alter table datacenter_node_identifiers add primary key (datacenter_node_id, system_name, version);

---- create above / drop below ----

-- Revert changes for datacenter_nodes
alter table datacenter_nodes drop constraint datacenter_nodes_pkey;
alter table datacenter_nodes drop constraint datacenter_nodes_cluster_id_hostname_version_key;
alter table datacenter_nodes drop column version;

-- Restore original constraints for datacenter_nodes
alter table datacenter_nodes add primary key (datacenter_node_id);
alter table datacenter_nodes add constraint datacenter_nodes_cluster_id_hostname_key unique (cluster_id, hostname);

-- Revert changes for datacenter_node_identifiers
alter table datacenter_node_identifiers drop constraint datacenter_node_identifiers_pkey;
alter table datacenter_node_identifiers drop column version;
alter table datacenter_node_identifiers add primary key (datacenter_node_id, system_name);

-- Restore original foreign key constraint
alter table datacenter_node_identifiers add constraint datacenter_node_identifiers_datacenter_node_id_fkey 
    foreign key (datacenter_node_id) references datacenter_nodes(datacenter_node_id);