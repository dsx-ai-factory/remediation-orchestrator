-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE slurm_nodes_reservations DROP CONSTRAINT IF EXISTS slurm_nodes_reservations_node_fkey;
ALTER TABLE slurm_nodes_partitions DROP CONSTRAINT IF EXISTS slurm_nodes_partitions_node_fkey;
ALTER TABLE slurm_nodes_reservations DROP CONSTRAINT IF EXISTS slurm_nodes_reservations_reservation_fkey;
ALTER TABLE slurm_nodes_partitions DROP CONSTRAINT IF EXISTS slurm_nodes_partitions_partition_fkey;

ALTER TABLE slurm_nodes_reservations DROP CONSTRAINT IF EXISTS slurm_nodes_reservations_unique;
ALTER TABLE slurm_nodes_partitions DROP CONSTRAINT IF EXISTS slurm_nodes_partitions_unique;

ALTER TABLE slurm_nodes DROP CONSTRAINT IF EXISTS slurm_nodes_pkey;
ALTER TABLE slurm_reservations DROP CONSTRAINT IF EXISTS slurm_reservations_pkey;
ALTER TABLE slurm_partitions DROP CONSTRAINT IF EXISTS slurm_partitions_pkey;

ALTER TABLE slurm_nodes ADD PRIMARY KEY (tenant_uuid, cluster_id, node_id);
ALTER TABLE slurm_reservations ADD PRIMARY KEY (tenant_uuid, cluster_id, name);
ALTER TABLE slurm_partitions ADD PRIMARY KEY (tenant_uuid, cluster_id, name);

ALTER TABLE slurm_nodes_reservations ADD CONSTRAINT slurm_nodes_reservations_unique UNIQUE (tenant_uuid, cluster_id, node_id, reservation_name);
ALTER TABLE slurm_nodes_partitions ADD CONSTRAINT slurm_nodes_partitions_unique UNIQUE (tenant_uuid, cluster_id, node_id, partition_name);

ALTER TABLE slurm_nodes_reservations ADD CONSTRAINT slurm_nodes_reservations_node_fkey
    FOREIGN KEY (tenant_uuid, cluster_id, node_id) REFERENCES slurm_nodes(tenant_uuid, cluster_id, node_id);
ALTER TABLE slurm_nodes_reservations ADD CONSTRAINT slurm_nodes_reservations_reservation_fkey
    FOREIGN KEY (tenant_uuid, cluster_id, reservation_name) REFERENCES slurm_reservations(tenant_uuid, cluster_id, name);
ALTER TABLE slurm_nodes_partitions ADD CONSTRAINT slurm_nodes_partitions_node_fkey
    FOREIGN KEY (tenant_uuid, cluster_id, node_id) REFERENCES slurm_nodes(tenant_uuid, cluster_id, node_id);
ALTER TABLE slurm_nodes_partitions ADD CONSTRAINT slurm_nodes_partitions_partition_fkey
    FOREIGN KEY (tenant_uuid, cluster_id, partition_name) REFERENCES slurm_partitions(tenant_uuid, cluster_id, name);

---- create above / drop below ----

ALTER TABLE slurm_nodes_reservations DROP CONSTRAINT IF EXISTS slurm_nodes_reservations_node_fkey;
ALTER TABLE slurm_nodes_partitions DROP CONSTRAINT IF EXISTS slurm_nodes_partitions_node_fkey;
ALTER TABLE slurm_nodes_reservations DROP CONSTRAINT IF EXISTS slurm_nodes_reservations_reservation_fkey;
ALTER TABLE slurm_nodes_partitions DROP CONSTRAINT IF EXISTS slurm_nodes_partitions_partition_fkey;

ALTER TABLE slurm_nodes_reservations DROP CONSTRAINT IF EXISTS slurm_nodes_reservations_unique;
ALTER TABLE slurm_nodes_partitions DROP CONSTRAINT IF EXISTS slurm_nodes_partitions_unique;

ALTER TABLE slurm_nodes DROP CONSTRAINT IF EXISTS slurm_nodes_pkey;
ALTER TABLE slurm_reservations DROP CONSTRAINT IF EXISTS slurm_reservations_pkey;
ALTER TABLE slurm_partitions DROP CONSTRAINT IF EXISTS slurm_partitions_pkey;

ALTER TABLE slurm_nodes ADD PRIMARY KEY (cluster_id, node_id);
ALTER TABLE slurm_reservations ADD PRIMARY KEY (cluster_id, name);
ALTER TABLE slurm_partitions ADD PRIMARY KEY (cluster_id, name);

ALTER TABLE slurm_nodes_reservations ADD CONSTRAINT slurm_nodes_reservations_unique UNIQUE (cluster_id, node_id, reservation_name);
ALTER TABLE slurm_nodes_partitions ADD CONSTRAINT slurm_nodes_partitions_unique UNIQUE (cluster_id, node_id, partition_name);

ALTER TABLE slurm_nodes_reservations ADD CONSTRAINT slurm_nodes_reservations_node_fkey
    FOREIGN KEY (cluster_id, node_id) REFERENCES slurm_nodes(cluster_id, node_id);
ALTER TABLE slurm_nodes_reservations ADD CONSTRAINT slurm_nodes_reservations_reservation_fkey
    FOREIGN KEY (cluster_id, reservation_name) REFERENCES slurm_reservations(cluster_id, name);
ALTER TABLE slurm_nodes_partitions ADD CONSTRAINT slurm_nodes_partitions_node_fkey
    FOREIGN KEY (cluster_id, node_id) REFERENCES slurm_nodes(cluster_id, node_id);
ALTER TABLE slurm_nodes_partitions ADD CONSTRAINT slurm_nodes_partitions_partition_fkey
    FOREIGN KEY (cluster_id, partition_name) REFERENCES slurm_partitions(cluster_id, name);
