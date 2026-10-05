-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Snapshot of the current NVLink topology, one row per member host, replaced
-- wholesale by every sync. Nothing upstream guarantees domain names unique;
-- same-named domains merge here, matching how every reader (hierarchy scopes,
-- the domains table, screen test pages) already keys domains by name. Rows are
-- deleted and reinserted each run, so updated_at is the sync time and
-- created_at would always equal it. rack and datahall are empty when Nautobot
-- has no assignment for the host.
CREATE TABLE nautobot_topology_nodes (
    tenant_uuid uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
    domain_name TEXT NOT NULL,
    hostname TEXT NOT NULL,
    rack TEXT NOT NULL DEFAULT '',
    datahall TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT pk_nautobot_topology_nodes PRIMARY KEY (tenant_uuid, domain_name, hostname)
);

CREATE INDEX idx_nautobot_topology_nodes_hostname
    ON nautobot_topology_nodes (tenant_uuid, hostname);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_nautobot_topology_nodes_hostname;

DROP TABLE IF EXISTS nautobot_topology_nodes;
