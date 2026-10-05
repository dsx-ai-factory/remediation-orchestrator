-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add an optional test target to screentest_pipeline_resets so a reset can scope to a single
-- screen test workflow instead of the whole domain. NULL test columns mean a domain-wide reset
-- (the existing pipeline_reset_domain behavior); a non-null pair scopes the cutoff to one test.
--
-- The unique index gains the two test columns and uses NULLS NOT DISTINCT so that domain-wide
-- rows (test columns NULL) still collide on retry under ON CONFLICT DO NOTHING, preserving the
-- Temporal-retry idempotency that migration 187 established. reset_at stays part of the key so
-- distinct resets over time still insert; only a retry of the same pinned reset_at collides.

ALTER TABLE screentest_pipeline_resets
    ADD COLUMN IF NOT EXISTS test_script_name   TEXT,
    ADD COLUMN IF NOT EXISTS test_workflow_name TEXT;

DROP INDEX IF EXISTS uq_screentest_pipeline_resets;

CREATE UNIQUE INDEX IF NOT EXISTS uq_screentest_pipeline_resets
    ON screentest_pipeline_resets (
        tenant_uuid, script_name, entrypoint_name, datacenter_node_id, reset_at DESC,
        test_script_name, test_workflow_name
    )
    NULLS NOT DISTINCT;

---- create above / drop below ----

DROP INDEX IF EXISTS uq_screentest_pipeline_resets;

CREATE UNIQUE INDEX IF NOT EXISTS uq_screentest_pipeline_resets
    ON screentest_pipeline_resets (tenant_uuid, script_name, entrypoint_name, datacenter_node_id, reset_at DESC);

ALTER TABLE screentest_pipeline_resets
    DROP COLUMN IF EXISTS test_workflow_name,
    DROP COLUMN IF EXISTS test_script_name;
