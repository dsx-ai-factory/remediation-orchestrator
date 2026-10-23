-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
