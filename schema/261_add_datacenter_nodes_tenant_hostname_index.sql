-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- Node listings filter by exact hostnames within a tenant. The unique key puts
-- cluster_id before hostname, so it cannot serve that lookup.
DROP INDEX CONCURRENTLY IF EXISTS idx_datacenter_nodes_tenant_hostname;

CREATE INDEX CONCURRENTLY idx_datacenter_nodes_tenant_hostname
    ON datacenter_nodes (tenant_uuid, hostname);

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_datacenter_nodes_tenant_hostname;
