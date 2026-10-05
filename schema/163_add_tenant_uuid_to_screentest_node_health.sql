-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add tenant_uuid to screentest_node_health_history and screentest_node_health
-- for multitenancy support.
--
-- Both PKs become compound for structural enforcement of tenant isolation,
-- matching the pattern established in 125_add_tenant_uuid_to_noderegistry.sql.
-- No FK is added from screentest_node_health to screentest_node_health_history:
-- the sync workflow writes remote instance IDs into screentest_node_health_history_id
-- without inserting those rows locally, so a FK would fail on every sync upsert.

-- 1. screentest_node_health_history: add column, rebuild PK as compound
ALTER TABLE screentest_node_health_history ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_health_history ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_node_health_history DROP CONSTRAINT IF EXISTS screentest_node_health_history_pkey;
ALTER TABLE screentest_node_health_history ADD PRIMARY KEY (tenant_uuid, id);

-- 2. screentest_node_health: add column, rebuild PK as compound
ALTER TABLE screentest_node_health ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_health ALTER COLUMN tenant_uuid SET NOT NULL;
ALTER TABLE screentest_node_health DROP CONSTRAINT IF EXISTS screentest_node_health_pkey;
ALTER TABLE screentest_node_health ADD PRIMARY KEY (tenant_uuid, datacenter_node_id);

---- create above / drop below ----

-- Revert screentest_node_health
ALTER TABLE screentest_node_health DROP CONSTRAINT IF EXISTS screentest_node_health_pkey;
ALTER TABLE screentest_node_health ADD PRIMARY KEY (datacenter_node_id);
ALTER TABLE screentest_node_health ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_node_health DROP COLUMN IF EXISTS tenant_uuid;

-- Revert screentest_node_health_history
ALTER TABLE screentest_node_health_history DROP CONSTRAINT IF EXISTS screentest_node_health_history_pkey;
ALTER TABLE screentest_node_health_history ADD PRIMARY KEY (id);
ALTER TABLE screentest_node_health_history ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_node_health_history DROP COLUMN IF EXISTS tenant_uuid;
