-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Agent run readers and writers now identify rows by tenant UUID, workflow ID,
-- and run ID, so different tenants can safely reuse the same workflow/run pair.

ALTER TABLE agent_runs
    DROP CONSTRAINT agent_runs_workflow_id_run_id_key;

---- create above / drop below ----

-- Rollback fails without changing the schema or data after different tenants
-- have stored the same workflow/run identity.
ALTER TABLE agent_runs
    ADD CONSTRAINT agent_runs_workflow_id_run_id_key
    UNIQUE (workflow_id, run_id);
