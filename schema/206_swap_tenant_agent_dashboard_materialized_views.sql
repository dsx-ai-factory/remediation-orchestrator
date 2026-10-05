-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Populate the staging views before acquiring locks on the live view names so
-- the refreshed snapshot and metadata swap commit atomically.

REFRESH MATERIALIZED VIEW agent_tool_path_stats_new;
REFRESH MATERIALIZED VIEW agent_run_duration_stats_overall_new;
REFRESH MATERIALIZED VIEW agent_run_duration_stats_hourly_new;
REFRESH MATERIALIZED VIEW agent_choice_stats_hourly_new;

ANALYZE agent_tool_path_stats_new;
ANALYZE agent_run_duration_stats_overall_new;
ANALYZE agent_run_duration_stats_hourly_new;
ANALYZE agent_choice_stats_hourly_new;

-- Rename indexes before views so the live-view ACCESS EXCLUSIVE lock phase
-- contains only the metadata swap.

ALTER INDEX idx_agent_tool_path_stats_unique
    RENAME TO idx_agent_tool_path_stats_unique_old;
ALTER INDEX idx_agent_tool_path_stats_day
    RENAME TO idx_agent_tool_path_stats_day_old;
ALTER INDEX idx_agent_tool_path_stats_total
    RENAME TO idx_agent_tool_path_stats_total_old;
ALTER INDEX idx_agent_tool_path_stats_choices
    RENAME TO idx_agent_tool_path_stats_choices_old;
ALTER INDEX idx_agent_run_duration_stats_overall_id
    RENAME TO idx_agent_run_duration_stats_overall_id_old;
ALTER INDEX idx_agent_run_duration_stats_hourly_bucket
    RENAME TO idx_agent_run_duration_stats_hourly_bucket_old;
ALTER INDEX idx_agent_run_duration_stats_hourly_bucket_unique
    RENAME TO idx_agent_run_duration_stats_hourly_bucket_unique_old;
ALTER INDEX idx_agent_choice_stats_hourly_bucket
    RENAME TO idx_agent_choice_stats_hourly_bucket_old;
ALTER INDEX idx_agent_choice_stats_hourly_choice
    RENAME TO idx_agent_choice_stats_hourly_choice_old;
ALTER INDEX idx_agent_choice_stats_hourly_unique
    RENAME TO idx_agent_choice_stats_hourly_unique_old;

ALTER INDEX idx_agent_tool_path_stats_unique_new
    RENAME TO idx_agent_tool_path_stats_unique;
ALTER INDEX idx_agent_tool_path_stats_day_new
    RENAME TO idx_agent_tool_path_stats_day;
ALTER INDEX idx_agent_tool_path_stats_total_new
    RENAME TO idx_agent_tool_path_stats_total;
ALTER INDEX idx_agent_tool_path_stats_choices_new
    RENAME TO idx_agent_tool_path_stats_choices;
ALTER INDEX idx_agent_run_duration_stats_overall_tenant_new
    RENAME TO idx_agent_run_duration_stats_overall_tenant;
ALTER INDEX idx_agent_run_duration_stats_hourly_tenant_bucket_new
    RENAME TO idx_agent_run_duration_stats_hourly_tenant_bucket;
ALTER INDEX idx_agent_choice_stats_hourly_choice_new
    RENAME TO idx_agent_choice_stats_hourly_choice;
ALTER INDEX idx_agent_choice_stats_hourly_unique_new
    RENAME TO idx_agent_choice_stats_hourly_unique;

ALTER MATERIALIZED VIEW agent_tool_path_stats
    RENAME TO agent_tool_path_stats_old;
ALTER MATERIALIZED VIEW agent_run_duration_stats_overall
    RENAME TO agent_run_duration_stats_overall_old;
ALTER MATERIALIZED VIEW agent_run_duration_stats_hourly
    RENAME TO agent_run_duration_stats_hourly_old;
ALTER MATERIALIZED VIEW agent_choice_stats_hourly
    RENAME TO agent_choice_stats_hourly_old;

ALTER MATERIALIZED VIEW agent_tool_path_stats_new
    RENAME TO agent_tool_path_stats;
ALTER MATERIALIZED VIEW agent_run_duration_stats_overall_new
    RENAME TO agent_run_duration_stats_overall;
ALTER MATERIALIZED VIEW agent_run_duration_stats_hourly_new
    RENAME TO agent_run_duration_stats_hourly;
ALTER MATERIALIZED VIEW agent_choice_stats_hourly_new
    RENAME TO agent_choice_stats_hourly;

---- create above / drop below ----

-- Populate the rollback views before acquiring locks on the live view names so
-- the refreshed snapshot and metadata swap commit atomically.

REFRESH MATERIALIZED VIEW agent_tool_path_stats_old;
REFRESH MATERIALIZED VIEW agent_run_duration_stats_overall_old;
REFRESH MATERIALIZED VIEW agent_run_duration_stats_hourly_old;
REFRESH MATERIALIZED VIEW agent_choice_stats_hourly_old;

ANALYZE agent_tool_path_stats_old;
ANALYZE agent_run_duration_stats_overall_old;
ANALYZE agent_run_duration_stats_hourly_old;
ANALYZE agent_choice_stats_hourly_old;

ALTER INDEX idx_agent_tool_path_stats_unique
    RENAME TO idx_agent_tool_path_stats_unique_new;
ALTER INDEX idx_agent_tool_path_stats_day
    RENAME TO idx_agent_tool_path_stats_day_new;
ALTER INDEX idx_agent_tool_path_stats_total
    RENAME TO idx_agent_tool_path_stats_total_new;
ALTER INDEX idx_agent_tool_path_stats_choices
    RENAME TO idx_agent_tool_path_stats_choices_new;
ALTER INDEX idx_agent_run_duration_stats_overall_tenant
    RENAME TO idx_agent_run_duration_stats_overall_tenant_new;
ALTER INDEX idx_agent_run_duration_stats_hourly_tenant_bucket
    RENAME TO idx_agent_run_duration_stats_hourly_tenant_bucket_new;
ALTER INDEX idx_agent_choice_stats_hourly_choice
    RENAME TO idx_agent_choice_stats_hourly_choice_new;
ALTER INDEX idx_agent_choice_stats_hourly_unique
    RENAME TO idx_agent_choice_stats_hourly_unique_new;

ALTER INDEX idx_agent_tool_path_stats_unique_old
    RENAME TO idx_agent_tool_path_stats_unique;
ALTER INDEX idx_agent_tool_path_stats_day_old
    RENAME TO idx_agent_tool_path_stats_day;
ALTER INDEX idx_agent_tool_path_stats_total_old
    RENAME TO idx_agent_tool_path_stats_total;
ALTER INDEX idx_agent_tool_path_stats_choices_old
    RENAME TO idx_agent_tool_path_stats_choices;
ALTER INDEX idx_agent_run_duration_stats_overall_id_old
    RENAME TO idx_agent_run_duration_stats_overall_id;
ALTER INDEX idx_agent_run_duration_stats_hourly_bucket_old
    RENAME TO idx_agent_run_duration_stats_hourly_bucket;
ALTER INDEX idx_agent_run_duration_stats_hourly_bucket_unique_old
    RENAME TO idx_agent_run_duration_stats_hourly_bucket_unique;
ALTER INDEX idx_agent_choice_stats_hourly_bucket_old
    RENAME TO idx_agent_choice_stats_hourly_bucket;
ALTER INDEX idx_agent_choice_stats_hourly_choice_old
    RENAME TO idx_agent_choice_stats_hourly_choice;
ALTER INDEX idx_agent_choice_stats_hourly_unique_old
    RENAME TO idx_agent_choice_stats_hourly_unique;

ALTER MATERIALIZED VIEW agent_tool_path_stats
    RENAME TO agent_tool_path_stats_new;
ALTER MATERIALIZED VIEW agent_run_duration_stats_overall
    RENAME TO agent_run_duration_stats_overall_new;
ALTER MATERIALIZED VIEW agent_run_duration_stats_hourly
    RENAME TO agent_run_duration_stats_hourly_new;
ALTER MATERIALIZED VIEW agent_choice_stats_hourly
    RENAME TO agent_choice_stats_hourly_new;

ALTER MATERIALIZED VIEW agent_tool_path_stats_old
    RENAME TO agent_tool_path_stats;
ALTER MATERIALIZED VIEW agent_run_duration_stats_overall_old
    RENAME TO agent_run_duration_stats_overall;
ALTER MATERIALIZED VIEW agent_run_duration_stats_hourly_old
    RENAME TO agent_run_duration_stats_hourly;
ALTER MATERIALIZED VIEW agent_choice_stats_hourly_old
    RENAME TO agent_choice_stats_hourly;
