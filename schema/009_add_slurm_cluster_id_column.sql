-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- first drop the dependent foreign key constraints
alter table slurm_nodes_reservations drop constraint slurm_nodes_reservations_node_id_fkey;
alter table slurm_nodes_partitions drop constraint slurm_nodes_partitions_node_id_fkey;
alter table slurm_nodes_reservations drop constraint slurm_nodes_reservations_reservation_name_fkey;
alter table slurm_nodes_partitions drop constraint slurm_nodes_partitions_partition_name_fkey;

-- add cluster_id to base tables with default value and update their primary keys
alter table slurm_nodes drop constraint slurm_nodes_pkey;
alter table slurm_nodes add column cluster_id text not null default 'default';
alter table slurm_nodes add primary key (cluster_id, node_id);

alter table slurm_reservations drop constraint slurm_reservations_pkey;
alter table slurm_reservations add column cluster_id text not null default 'default';
alter table slurm_reservations add primary key (cluster_id, name);

alter table slurm_partitions drop constraint slurm_partitions_pkey;
alter table slurm_partitions add column cluster_id text not null default 'default';
alter table slurm_partitions add primary key (cluster_id, name);

-- add cluster_id to junction tables with default value and update their constraints
alter table slurm_nodes_reservations add column cluster_id text not null default 'default';
alter table slurm_nodes_reservations drop constraint slurm_nodes_reservations_node_id_reservation_name_key;
alter table slurm_nodes_reservations add constraint slurm_nodes_reservations_unique unique (cluster_id, node_id, reservation_name);
alter table slurm_nodes_reservations add constraint slurm_nodes_reservations_node_fkey 
    foreign key (cluster_id, node_id) references slurm_nodes(cluster_id, node_id);
alter table slurm_nodes_reservations add constraint slurm_nodes_reservations_reservation_fkey
    foreign key (cluster_id, reservation_name) references slurm_reservations(cluster_id, name);

alter table slurm_nodes_partitions add column cluster_id text not null default 'default';
alter table slurm_nodes_partitions drop constraint slurm_nodes_partitions_node_id_partition_name_key;
alter table slurm_nodes_partitions add constraint slurm_nodes_partitions_unique unique (cluster_id, node_id, partition_name);
alter table slurm_nodes_partitions add constraint slurm_nodes_partitions_node_fkey 
    foreign key (cluster_id, node_id) references slurm_nodes(cluster_id, node_id);
alter table slurm_nodes_partitions add constraint slurm_nodes_partitions_partition_fkey
    foreign key (cluster_id, partition_name) references slurm_partitions(cluster_id, name);

-- After all columns are added, we remove the defaults
alter table slurm_nodes alter column cluster_id drop default;
alter table slurm_reservations alter column cluster_id drop default;
alter table slurm_partitions alter column cluster_id drop default;
alter table slurm_nodes_reservations alter column cluster_id drop default;
alter table slurm_nodes_partitions alter column cluster_id drop default;

---- create above / drop below ----

-- restore original schema
alter table slurm_nodes_reservations drop constraint slurm_nodes_reservations_node_fkey;
alter table slurm_nodes_partitions drop constraint slurm_nodes_partitions_node_fkey;
alter table slurm_nodes_reservations drop constraint slurm_nodes_reservations_reservation_fkey;
alter table slurm_nodes_partitions drop constraint slurm_nodes_partitions_partition_fkey;

alter table slurm_nodes_reservations drop constraint slurm_nodes_reservations_unique;
alter table slurm_nodes_partitions drop constraint slurm_nodes_partitions_unique;

alter table slurm_nodes drop constraint slurm_nodes_pkey;
alter table slurm_reservations drop constraint slurm_reservations_pkey;
alter table slurm_partitions drop constraint slurm_partitions_pkey;

alter table slurm_nodes drop column cluster_id;
alter table slurm_reservations drop column cluster_id;
alter table slurm_partitions drop column cluster_id;

alter table slurm_nodes add primary key (node_id);
alter table slurm_reservations add primary key (name);
alter table slurm_partitions add primary key (name);

alter table slurm_nodes_reservations drop column cluster_id;
alter table slurm_nodes_partitions drop column cluster_id;

alter table slurm_nodes_reservations add constraint slurm_nodes_reservations_node_id_reservation_name_key unique (node_id, reservation_name);
alter table slurm_nodes_partitions add constraint slurm_nodes_partitions_node_id_partition_name_key unique (node_id, partition_name);

alter table slurm_nodes_reservations add constraint slurm_nodes_reservations_node_id_fkey foreign key (node_id) references slurm_nodes(node_id);
alter table slurm_nodes_partitions add constraint slurm_nodes_partitions_node_id_fkey foreign key (node_id) references slurm_nodes(node_id);
alter table slurm_nodes_reservations add constraint slurm_nodes_reservations_reservation_name_fkey foreign key (reservation_name) references slurm_reservations(name);
alter table slurm_nodes_partitions add constraint slurm_nodes_partitions_partition_name_fkey foreign key (partition_name) references slurm_partitions(name);

