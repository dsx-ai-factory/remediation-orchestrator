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

-- Accelerates window functions: FIRST_VALUE() OVER (PARTITION BY workflow_run_id ORDER BY sequence_id DESC)
-- Prevents table scan when finding latest function call per workflow
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_script_workflow_events_latest_functions 
ON script_workflow_events(workflow_run_id, sequence_id DESC) 
WHERE event_type = 'FunctionCall';

-- Prevents table scan when filtering by event_type
-- Accelerates: WHERE event_type = 'FunctionCall' and WHERE event_type IN (...)
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_script_workflow_events_event_type 
ON script_workflow_events(event_type);

-- Optimizes workflow listing queries with status filter and time-based sorting
-- Accelerates: WHERE status = 'RUNNING' ORDER BY started_at DESC LIMIT/OFFSET
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_script_workflow_runs_status_started_at 
ON script_workflow_runs(status, started_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_script_workflow_runs_status_started_at;
DROP INDEX IF EXISTS idx_script_workflow_events_event_type;
DROP INDEX IF EXISTS idx_script_workflow_events_latest_functions;