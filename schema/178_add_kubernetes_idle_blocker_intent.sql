-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE kubernetes_idle_blocker_intent (
    tenant_uuid uuid NOT NULL,
    cluster_name text NOT NULL,
    node_uid text NOT NULL,
    node_name text NOT NULL,
    namespace text NOT NULL DEFAULT 'default',
    image text NOT NULL DEFAULT 'registry.k8s.io/pause:3.9',
    released_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_uuid, cluster_name, node_uid)
);

CREATE INDEX IF NOT EXISTS idx_kubernetes_idle_blocker_intent_node_name
    ON kubernetes_idle_blocker_intent (tenant_uuid, cluster_name, node_name);

CREATE INDEX IF NOT EXISTS idx_kubernetes_idle_blocker_intent_active
    ON kubernetes_idle_blocker_intent (tenant_uuid, cluster_name)
    WHERE released_at IS NULL;

ANALYZE public.kubernetes_idle_blocker_intent;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_kubernetes_idle_blocker_intent_active;
DROP INDEX IF EXISTS idx_kubernetes_idle_blocker_intent_node_name;

DROP TABLE IF EXISTS kubernetes_idle_blocker_intent;
