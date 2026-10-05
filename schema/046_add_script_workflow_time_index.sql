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

-- Composite index for filtering workflow runs by script_name, workflow_name, and time range
-- Eliminates sequential scans when filtering function stats by script and workflow
-- Column order: equality filters first (script_name, workflow_name), range filter last (started_at)
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_script_workflow_runs_script_workflow_time
ON script_workflow_runs(script_name, workflow_name, started_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_script_workflow_runs_script_workflow_time;
