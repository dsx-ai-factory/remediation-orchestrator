-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE kubernetes_nodes ADD COLUMN IF NOT EXISTS uid text;
ALTER TABLE kubernetes_nodes ADD COLUMN IF NOT EXISTS internal_ip inet;

CREATE UNIQUE INDEX IF NOT EXISTS idx_kubernetes_nodes_tenant_uid
    ON kubernetes_nodes (tenant_uuid, uid)
    WHERE uid IS NOT NULL AND uid <> '';

ANALYZE public.kubernetes_nodes;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_kubernetes_nodes_tenant_uid;

ALTER TABLE kubernetes_nodes DROP COLUMN IF EXISTS internal_ip;
ALTER TABLE kubernetes_nodes DROP COLUMN IF EXISTS uid;
