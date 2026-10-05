-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
