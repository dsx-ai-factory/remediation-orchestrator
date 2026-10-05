-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE screentest_pipeline_node_state ADD COLUMN script_name     TEXT NOT NULL DEFAULT '';
ALTER TABLE screentest_pipeline_node_state ADD COLUMN entrypoint_name TEXT NOT NULL DEFAULT '';

ALTER TABLE screentest_pipeline_node_state DROP CONSTRAINT screentest_pipeline_node_state_pkey;
ALTER TABLE screentest_pipeline_node_state
    ADD PRIMARY KEY (datacenter_node_id, script_name, entrypoint_name);

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_node_state_tenant_script_entrypoint
    ON screentest_pipeline_node_state (tenant_uuid, script_name, entrypoint_name);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_pipeline_node_state_tenant_script_entrypoint;

ALTER TABLE screentest_pipeline_node_state DROP CONSTRAINT screentest_pipeline_node_state_pkey;
ALTER TABLE screentest_pipeline_node_state ADD PRIMARY KEY (datacenter_node_id);

ALTER TABLE screentest_pipeline_node_state DROP COLUMN entrypoint_name;
ALTER TABLE screentest_pipeline_node_state DROP COLUMN script_name;
