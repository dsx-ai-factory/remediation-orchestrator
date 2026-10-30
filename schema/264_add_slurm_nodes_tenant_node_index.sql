-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- Node reads filter by exact node ID within a tenant. The primary key puts
-- cluster_id before node_id, and cluster_id is deprecated, so the key cannot
-- serve that lookup.
DROP INDEX CONCURRENTLY IF EXISTS idx_slurm_nodes_tenant_node;

CREATE INDEX CONCURRENTLY idx_slurm_nodes_tenant_node
    ON slurm_nodes (tenant_uuid, node_id);

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_slurm_nodes_tenant_node;
