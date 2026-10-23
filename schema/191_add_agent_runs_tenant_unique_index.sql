-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- Failed concurrent builds can leave an invalid same-name index that
-- IF NOT EXISTS would accept. Rebuild the migration-owned index so retries
-- converge while the legacy global constraint preserves uniqueness.
DROP INDEX CONCURRENTLY IF EXISTS agent_runs_tenant_workflow_run_key;

CREATE UNIQUE INDEX CONCURRENTLY agent_runs_tenant_workflow_run_key
    ON agent_runs (tenant_uuid, workflow_id, run_id);

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS agent_runs_tenant_workflow_run_key;
