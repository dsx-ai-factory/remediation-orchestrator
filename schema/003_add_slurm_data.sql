-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

create table slurm_nodes (
  node_id text primary key,
  scontrol_state text[] not null,
  reason text,
  updated_at timestamptz not null default now()
);

create table slurm_reservations (
  name text primary key,
  start_time timestamptz not null,
  end_time timestamptz not null,
  flags text[] not null default '{}',
  updated_at timestamptz not null default now()
);

create table slurm_partitions (
  name text primary key,
  updated_at timestamptz not null default now()
);

create table slurm_nodes_reservations (
  node_id text references slurm_nodes(node_id),
  reservation_name text references slurm_reservations(name),
  updated_at timestamptz not null default now(),
  UNIQUE (node_id, reservation_name)
);

create table slurm_nodes_partitions (
  node_id text references slurm_nodes(node_id),
  partition_name text references slurm_partitions(name),
  updated_at timestamptz not null default now(),
  UNIQUE (node_id, partition_name)
);


---- create above / drop below ----


drop table slurm_nodes;
drop table slurm_reservations;
drop table slurm_partitions;
drop table slurm_nodes_reservations;
drop table slurm_nodes_partitions;
