-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE slurm_topology_blocks (
    cluster_id TEXT NOT NULL,
    name TEXT NOT NULL,
    index INTEGER NOT NULL,
    size INTEGER NOT NULL,
    pattern TEXT NOT NULL,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    CONSTRAINT pk_slurm_topology PRIMARY KEY (cluster_id, index)
);

CREATE INDEX idx_slurm_topology_cluster_id ON slurm_topology_blocks(cluster_id);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_slurm_topology_cluster_id;

DROP TABLE IF EXISTS slurm_topology;
