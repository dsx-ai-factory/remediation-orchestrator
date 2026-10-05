-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Script Indexer: Complete schema for workflow execution tracking and analytics
-- Provides opt-in analytics and introspection for maestro script workflows

-- Table: script_workflow_runs
-- Tracks workflow executions with versioned indexing and error states
CREATE TABLE IF NOT EXISTS script_workflow_runs (
    id BIGSERIAL PRIMARY KEY,
    
    -- Temporal Workflow Identity
    workflow_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    
    -- Script Context (populated during analysis phase)
    script_id UUID NULL, -- Nullable to allow two-stage discovery→analysis process
    script_name TEXT NOT NULL,
    script_sha256 TEXT NOT NULL,
    
    -- Execution Context
    execution_metadata JSONB NOT NULL DEFAULT '{}',
    
    -- Execution Status and Timing
    started_at TIMESTAMPTZ NOT NULL,
    completed_at TIMESTAMPTZ NULL,
    status TEXT NOT NULL, -- RUNNING, COMPLETED, FAILED, INDEXING_ERROR, etc.
    
    -- Indexing Metadata
    indexed_by_version INT NOT NULL, -- Version of indexer that processed this run
    script_workflow_indexed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_analyzed_at TIMESTAMPTZ NULL,
    
    -- Error Handling for Indexing Issues
    indexing_error TEXT NULL,
    indexing_retries INT NOT NULL DEFAULT 0,
    
    -- Audit Trail
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    
    -- Ensure unique workflow execution tracking
    UNIQUE(workflow_id, run_id)
);

-- Core lookup indexes for efficient querying
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_workflow_id ON script_workflow_runs(workflow_id);
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_script_name ON script_workflow_runs(script_name);
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_status ON script_workflow_runs(status);
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_started_at ON script_workflow_runs(started_at DESC);

-- Indexing and analytics focused indexes
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_indexed_version ON script_workflow_runs(indexed_by_version);
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_last_analyzed ON script_workflow_runs(last_analyzed_at) WHERE last_analyzed_at IS NOT NULL;

-- Error handling indexes
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_indexing_errors ON script_workflow_runs(status) WHERE status = 'INDEXING_ERROR';
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_retry_candidates ON script_workflow_runs(indexing_retries, updated_at) WHERE indexing_error IS NOT NULL;

-- Composite indexes for common analytics queries
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_script_time ON script_workflow_runs(script_name, started_at DESC);

-- Table: script_workflow_events  
-- Stores detailed workflow execution events for analytics and event correlation
CREATE TABLE IF NOT EXISTS script_workflow_events (
    id BIGSERIAL PRIMARY KEY,
    workflow_run_id BIGINT NOT NULL REFERENCES script_workflow_runs(id) ON DELETE CASCADE,
    
    -- Event Identity (Immutable sequence from analysis)
    sequence_id INT NOT NULL,
    event_type TEXT NOT NULL, -- FunctionCall, FunctionReturn, ActivityStart, etc.
    
    -- Event Details (stored as flexible JSONB)
    event_data JSONB NOT NULL,
    timing_info JSONB NULL,
    
    -- Extracted fields for efficient querying (denormalized)
    function_name TEXT NULL, -- Extracted from event_data for function events
    activity_type TEXT NULL, -- Extracted from event_data for activity events
    position TEXT NULL, -- Source code position if available
    
    -- Event Correlation
    parent_sequence_id INT NULL, -- Links returns/errors to their originating calls
    
    -- Timing Information
    event_timestamp TIMESTAMPTZ NULL, -- Workflow time when event occurred
    
    -- Audit Trail
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    
    -- Ensure unique events per workflow run
    UNIQUE(workflow_run_id, sequence_id)
);

-- Primary lookup indexes
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_workflow_run_id ON script_workflow_events(workflow_run_id);
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_type_timestamp ON script_workflow_events(event_type, event_timestamp) WHERE event_timestamp IS NOT NULL;

-- Function and activity analysis indexes
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_function_name ON script_workflow_events(function_name) WHERE function_name IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_activity_type ON script_workflow_events(activity_type) WHERE activity_type IS NOT NULL;

-- Event correlation indexes
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_sequence_correlation ON script_workflow_events(workflow_run_id, parent_sequence_id) WHERE parent_sequence_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_parent_sequence ON script_workflow_events(parent_sequence_id) WHERE parent_sequence_id IS NOT NULL;

-- JSONB indexes for event data queries (using GIN)
CREATE INDEX IF NOT EXISTS idx_script_workflow_events_event_data_gin ON script_workflow_events USING GIN (event_data);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_script_workflow_events_event_data_gin;
DROP INDEX IF EXISTS idx_script_workflow_events_parent_sequence;
DROP INDEX IF EXISTS idx_script_workflow_events_sequence_correlation;
DROP INDEX IF EXISTS idx_script_workflow_events_activity_type;
DROP INDEX IF EXISTS idx_script_workflow_events_function_name;
DROP INDEX IF EXISTS idx_script_workflow_events_type_timestamp;
DROP INDEX IF EXISTS idx_script_workflow_events_workflow_run_id;
DROP TABLE IF EXISTS script_workflow_events;

DROP INDEX IF EXISTS idx_script_workflow_runs_script_time;
DROP INDEX IF EXISTS idx_script_workflow_runs_retry_candidates;
DROP INDEX IF EXISTS idx_script_workflow_runs_indexing_errors;
DROP INDEX IF EXISTS idx_script_workflow_runs_last_analyzed;
DROP INDEX IF EXISTS idx_script_workflow_runs_indexed_version;
DROP INDEX IF EXISTS idx_script_workflow_runs_started_at;
DROP INDEX IF EXISTS idx_script_workflow_runs_status;
DROP INDEX IF EXISTS idx_script_workflow_runs_script_name;
DROP INDEX IF EXISTS idx_script_workflow_runs_workflow_id;
DROP TABLE IF EXISTS script_workflow_runs;