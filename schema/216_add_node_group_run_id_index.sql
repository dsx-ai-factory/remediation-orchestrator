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

-- No existing index on screentest_node_group_runs leads with run_id: migration
-- 092 indexes phase_run_id and workflow_id, and 165 adds backing indexes for
-- the (tenant_uuid, id) primary key and the (tenant_uuid, phase_run_id,
-- group_id) unique constraint.
--
-- Three readers probe the table by (tenant_uuid, run_id) and all three scan
-- today: screentest_data.go GetNodeGroupRunByRunID, the correlated subquery in
-- results/metric_trend_store.go, and the screen test run analysis list, which makes it the
-- driving leg of a paged query run three times per page load.
--
-- Preventive, not a fix: the table measured ~11k rows / 11 MB, where the scan
-- costs about a millisecond and the planner may not choose this index at all.
-- It is here because the access path is unindexed and gaining consumers, and
-- because dropping an unused index is cheaper than diagnosing a slow one.
--
-- Leading with tenant_uuid matches the join's other predicate and the
-- convention the tenant-scoped indexes elsewhere follow.
--
-- Failed concurrent builds leave an invalid same-name index that IF NOT EXISTS
-- would accept, so drop first to make retries converge.
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_node_group_runs_tenant_run_id;

CREATE INDEX CONCURRENTLY idx_screentest_node_group_runs_tenant_run_id
    ON screentest_node_group_runs (tenant_uuid, run_id);

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_node_group_runs_tenant_run_id;
