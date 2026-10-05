-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Migration 179: switch kubernetes_nodes identity from (tenant, name, cluster) to (tenant, cluster, uid).
--
-- Destructive step (intentional): rows with NULL or empty uid pre-date UID collection (migration 174).
-- They are removed so uid can be NOT NULL and the unique key can move to uid. Rollback below restores
-- schema constraints only; deleted rows are not restored.
--
-- Recovery: the kubernetes module scheduled sync (kubernetes/sync_nodes, [modules.kubernetes]
-- sync_nodes_interval, default 5m) lists nodes from the cluster API and upserts kubernetes_nodes by
-- (tenant_uuid, cluster_name, uid). Expect node inventory to repopulate within one sync interval
-- after deploy. Noderegistry sync (populate_node_registry) refreshes datacenter_nodes from the same
-- K8s inventory on its own interval; it does not read kubernetes_nodes.
--
-- Pre-flight (optional): SELECT count(*) FROM kubernetes_nodes WHERE uid IS NULL OR uid = '';
-- Non-zero is expected on upgrades from pre-174 code; those rows are replaced on the next sync.
-- Downstream state keyed by node UID (e.g. kubernetes_idle_blocker_intent) is preserved for the
-- same Kubernetes node instance; nothing references kubernetes_nodes.id.
DELETE FROM kubernetes_nodes WHERE uid IS NULL OR uid = '';

ALTER TABLE kubernetes_nodes ALTER COLUMN uid SET NOT NULL;

ALTER TABLE kubernetes_nodes DROP CONSTRAINT IF EXISTS kubernetes_nodes_tenant_name_cluster_name_key;

ALTER TABLE kubernetes_nodes ADD CONSTRAINT kubernetes_nodes_tenant_cluster_uid_key
    UNIQUE (tenant_uuid, cluster_name, uid);

CREATE INDEX IF NOT EXISTS idx_kubernetes_nodes_tenant_cluster_name
    ON kubernetes_nodes (tenant_uuid, cluster_name, name);

DROP INDEX IF EXISTS idx_kubernetes_nodes_tenant_uid;

ANALYZE public.kubernetes_nodes;

---- create above / drop below ----

CREATE UNIQUE INDEX IF NOT EXISTS idx_kubernetes_nodes_tenant_uid
    ON kubernetes_nodes (tenant_uuid, uid)
    WHERE uid IS NOT NULL AND uid <> '';

DROP INDEX IF EXISTS idx_kubernetes_nodes_tenant_cluster_name;

ALTER TABLE kubernetes_nodes DROP CONSTRAINT IF EXISTS kubernetes_nodes_tenant_cluster_uid_key;

ALTER TABLE kubernetes_nodes ADD CONSTRAINT kubernetes_nodes_tenant_name_cluster_name_key
    UNIQUE (tenant_uuid, name, cluster_name);

ALTER TABLE kubernetes_nodes ALTER COLUMN uid DROP NOT NULL;
