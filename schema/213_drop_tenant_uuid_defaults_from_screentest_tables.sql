-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Fail-loud cutover for screentest tenant isolation.
--
-- Every screentest tenant_uuid column was added with
-- DEFAULT '00000000-0000-0000-0000-000000000001' as rollout scaffolding
-- (migrations 165, 163, 173, 175, 180). While the DEFAULT exists, an INSERT
-- that omits tenant_uuid
-- silently lands the row in the default tenant instead of failing. This removes
-- the scaffolding so a column-omitting write raises a NOT NULL violation. The
-- column stays NOT NULL; this is the last schema step and the GA gate for
-- enabling a real second tenant. Metadata-only change (no table rewrite).
--
-- Scope note: this is a DB-layer backstop. It catches inserts that
-- omit the column (direct SQL, or future code that forgets it). It does NOT make
-- a context-less Go write fail, because the write paths resolve tenant via
-- tenantcontext.ResolveUUIDFromContextWithDefault, which supplies the default
-- tenant UUID when the context carries no tenant. Making a missing-tenant write
-- fail loud at the Go layer is tracked separately.

-- Core run cluster (mig 165, query scoping)
ALTER TABLE screentest_runs ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_runs_nodes ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_tag ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_tags ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_subscriptions ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_node_locks ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_phase_runs ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_node_group_runs ALTER COLUMN tenant_uuid DROP DEFAULT;

-- Node health cluster (mig 163, query scoping)
ALTER TABLE screentest_node_health_history ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_node_health ALTER COLUMN tenant_uuid DROP DEFAULT;

-- History (mig 173)
ALTER TABLE screentest_history ALTER COLUMN tenant_uuid DROP DEFAULT;

-- Results cluster (mig 175)
ALTER TABLE screentest_run_summaries ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_results ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_results_nodes ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_result_metrics ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_test_failures ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_overrides ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_artifacts ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_run_analyses ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_classification_corrections ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_classification_metrics ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE screentest_failure_classifications ALTER COLUMN tenant_uuid DROP DEFAULT;

-- Dynamic thresholds (mig 180)
ALTER TABLE screentest_dynamic_thresholds ALTER COLUMN tenant_uuid DROP DEFAULT;

---- create above / drop below ----

-- Rollback restores the DEFAULT scaffolding on every table so a downgraded
-- deployment behaves exactly as before this migration.
ALTER TABLE screentest_runs ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_runs_nodes ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_tag ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_tags ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_subscriptions ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_locks ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_phase_runs ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_group_runs ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_health_history ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_node_health ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_history ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_summaries ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_results ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_results_nodes ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_result_metrics ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_test_failures ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_overrides ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_artifacts ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_run_analyses ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_classification_corrections ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_classification_metrics ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_failure_classifications ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE screentest_dynamic_thresholds ALTER COLUMN tenant_uuid SET DEFAULT '00000000-0000-0000-0000-000000000001';
