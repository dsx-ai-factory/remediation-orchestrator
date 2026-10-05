-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add tenant_uuid to datacenter_nodes and datacenter_node_identifiers for multitenancy support.
-- PG11+ fast-path: ADD COLUMN with DEFAULT backfills existing rows automatically
-- and prevents concurrent INSERTs from producing NULLs.
--
-- Both tables have PKs that must include tenant_uuid so rows across tenants
-- cannot collide on datacenter_node_id or on (datacenter_node_id, system_name).
-- datacenter_nodes also has a unique (cluster_id, hostname, version) constraint
-- that must be widened to include tenant_uuid so two tenants can legitimately
-- share the same (cluster_id, hostname).

-- 1. datacenter_nodes: add column, rebuild PK, rebuild unique constraints
ALTER TABLE datacenter_nodes ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE datacenter_nodes ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE datacenter_nodes DROP CONSTRAINT IF EXISTS datacenter_nodes_pkey;
ALTER TABLE datacenter_nodes ADD PRIMARY KEY (tenant_uuid, datacenter_node_id, version);
ALTER TABLE datacenter_nodes DROP CONSTRAINT IF EXISTS datacenter_nodes_cluster_id_hostname_version_key;
ALTER TABLE datacenter_nodes ADD CONSTRAINT datacenter_nodes_cluster_id_hostname_version_key UNIQUE (tenant_uuid, cluster_id, hostname, version);
-- Partial unique index from migration 041 must also include tenant_uuid so two tenants
-- can legitimately share the same (cluster_id, ip) for non-null IPs.
DROP INDEX IF EXISTS idx_datacenter_nodes_cluster_ip_version_unique;
CREATE UNIQUE INDEX idx_datacenter_nodes_cluster_ip_version_unique
    ON datacenter_nodes (tenant_uuid, cluster_id, ip, version)
    WHERE ip IS NOT NULL;

-- 2. datacenter_node_identifiers: add column, rebuild PK
ALTER TABLE datacenter_node_identifiers ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE datacenter_node_identifiers ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE datacenter_node_identifiers DROP CONSTRAINT IF EXISTS datacenter_node_identifiers_pkey;
ALTER TABLE datacenter_node_identifiers ADD PRIMARY KEY (tenant_uuid, datacenter_node_id, system_name, version);

---- create above / drop below ----

-- Revert datacenter_node_identifiers
ALTER TABLE datacenter_node_identifiers DROP CONSTRAINT IF EXISTS datacenter_node_identifiers_pkey;
ALTER TABLE datacenter_node_identifiers ADD PRIMARY KEY (datacenter_node_id, system_name, version);
ALTER TABLE datacenter_node_identifiers ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE datacenter_node_identifiers DROP COLUMN IF EXISTS tenant_uuid;

-- Revert datacenter_nodes
DROP INDEX IF EXISTS idx_datacenter_nodes_cluster_ip_version_unique;
CREATE UNIQUE INDEX idx_datacenter_nodes_cluster_ip_version_unique
    ON datacenter_nodes (cluster_id, ip, version)
    WHERE ip IS NOT NULL;
ALTER TABLE datacenter_nodes DROP CONSTRAINT IF EXISTS datacenter_nodes_cluster_id_hostname_version_key;
ALTER TABLE datacenter_nodes ADD CONSTRAINT datacenter_nodes_cluster_id_hostname_version_key UNIQUE (cluster_id, hostname, version);
ALTER TABLE datacenter_nodes DROP CONSTRAINT IF EXISTS datacenter_nodes_pkey;
ALTER TABLE datacenter_nodes ADD PRIMARY KEY (datacenter_node_id, version);
ALTER TABLE datacenter_nodes ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE datacenter_nodes DROP COLUMN IF EXISTS tenant_uuid;
