-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE kubernetes_nodes ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE kubernetes_nodes ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE kubernetes_nodes DROP CONSTRAINT IF EXISTS kubernetes_nodes_name_cluster_name_key;
ALTER TABLE kubernetes_nodes ADD CONSTRAINT kubernetes_nodes_tenant_name_cluster_name_key UNIQUE (tenant_uuid, name, cluster_name);

CREATE INDEX IF NOT EXISTS idx_kubernetes_nodes_tenant_cluster_name
    ON kubernetes_nodes (tenant_uuid, cluster_name, name);

ANALYZE public.kubernetes_nodes;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_kubernetes_nodes_tenant_cluster_name;

ALTER TABLE kubernetes_nodes DROP CONSTRAINT IF EXISTS kubernetes_nodes_tenant_name_cluster_name_key;
ALTER TABLE kubernetes_nodes ADD CONSTRAINT kubernetes_nodes_name_cluster_name_key UNIQUE (name, cluster_name);

ALTER TABLE kubernetes_nodes ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE kubernetes_nodes DROP COLUMN IF EXISTS tenant_uuid;
