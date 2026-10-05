-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Drop the legacy UNIQUE(workflow_id, run_id) constraint now that all code uses
-- UNIQUE(tenant_uuid, workflow_id, run_id) from migration 105.

ALTER TABLE script_workflow_runs DROP CONSTRAINT IF EXISTS script_workflow_runs_workflow_id_run_id_key;

---- create above / drop below ----

-- WARNING: This rollback will fail if cross-tenant rows with the same
-- (workflow_id, run_id) exist. Clean up duplicate pairs first.
ALTER TABLE script_workflow_runs ADD CONSTRAINT script_workflow_runs_workflow_id_run_id_key UNIQUE (workflow_id, run_id);
