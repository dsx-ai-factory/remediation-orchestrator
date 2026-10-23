-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Drop the legacy UNIQUE(workflow_id, run_id) constraint now that all code uses
-- UNIQUE(tenant_uuid, workflow_id, run_id) from migration 105.

ALTER TABLE script_workflow_runs DROP CONSTRAINT IF EXISTS script_workflow_runs_workflow_id_run_id_key;

---- create above / drop below ----

-- WARNING: This rollback will fail if cross-tenant rows with the same
-- (workflow_id, run_id) exist. Clean up duplicate pairs first.
ALTER TABLE script_workflow_runs ADD CONSTRAINT script_workflow_runs_workflow_id_run_id_key UNIQUE (workflow_id, run_id);
