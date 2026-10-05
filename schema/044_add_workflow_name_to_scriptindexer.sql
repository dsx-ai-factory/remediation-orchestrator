-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add workflow_name column to script_workflow_runs table
-- This allows tracking which specific workflow within a script is being executed,
-- since one script file can define multiple workflows

ALTER TABLE script_workflow_runs 
ADD COLUMN workflow_name TEXT NULL; -- Nullable since existing records won't have this populated initially

-- Add index for efficient filtering by workflow name
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_workflow_name ON script_workflow_runs(workflow_name) WHERE workflow_name IS NOT NULL;

-- Add composite index for script_name + workflow_name queries
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_script_workflow ON script_workflow_runs(script_name, workflow_name) WHERE workflow_name IS NOT NULL;

-- Add efficient indexes for event querying by function name and time ranges
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_time_function ON script_workflow_events(created_at, function_name);

-- Add index for event timestamp queries (workflow execution time vs insertion time)
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_event_timestamp ON script_workflow_events(event_timestamp);

-- Add index for efficient retry filtering based on indexing errors
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_retry_filter ON script_workflow_runs(indexing_error, indexing_retries);

-- Reset indexing errors for workflows stuck with old INDEXING_ERROR status
-- This allows them to be re-indexed with the fixes we've implemented
UPDATE script_workflow_runs 
SET 
    indexing_error = NULL,
    indexing_retries = 0,
    last_analyzed_at = NULL  -- Force re-analysis
WHERE status = 'INDEXING_ERROR';

-- Force re-analysis of all workflows to populate workflow_name field
-- This ensures the new workflow_name field gets populated for existing records
UPDATE script_workflow_runs 
SET last_analyzed_at = NULL;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_script_workflow_runs_retry_filter;
DROP INDEX IF EXISTS idx_script_workflow_events_event_timestamp;
DROP INDEX IF EXISTS idx_script_workflow_events_time_function;
DROP INDEX IF EXISTS idx_script_workflow_runs_script_workflow;
DROP INDEX IF EXISTS idx_script_workflow_runs_workflow_name;
ALTER TABLE script_workflow_runs DROP COLUMN IF EXISTS workflow_name;