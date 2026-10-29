-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Refresh planner statistics after migrations 163, 165, 173, 175 and 180 added
-- tenant_uuid to the screentest tables with a fast-path default. Existing rows
-- read as the default tenant without a table rewrite, so autoanalyze may not
-- create stats for the new column promptly.

ANALYZE public.screentest_classification_corrections;
ANALYZE public.screentest_classification_metrics;
ANALYZE public.screentest_dynamic_thresholds;
ANALYZE public.screentest_failure_classifications;
ANALYZE public.screentest_history;
ANALYZE public.screentest_node_group_runs;
ANALYZE public.screentest_node_health;
ANALYZE public.screentest_node_health_history;
ANALYZE public.screentest_node_locks;
ANALYZE public.screentest_overrides;
ANALYZE public.screentest_phase_runs;
ANALYZE public.screentest_run_analyses;
ANALYZE public.screentest_run_artifacts;
ANALYZE public.screentest_run_result_metrics;
ANALYZE public.screentest_run_results;
ANALYZE public.screentest_run_results_nodes;
ANALYZE public.screentest_run_summaries;
ANALYZE public.screentest_run_tag;
ANALYZE public.screentest_runs;
ANALYZE public.screentest_runs_nodes;
ANALYZE public.screentest_subscriptions;
ANALYZE public.screentest_tags;
ANALYZE public.screentest_test_failures;

---- create above / drop below ----

-- One-way: planner statistics refresh has no schema rollback.
