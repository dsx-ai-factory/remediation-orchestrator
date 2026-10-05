-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Create enum for screentest event types
CREATE TYPE screentest_event_type AS ENUM (
    'RUNNING',
    'PASSED', 
    'FAILED'
);

CREATE TYPE screentest_entity_type AS ENUM (
    'orchestration',
    'phase',
    'group'
);

-- Create the screentest history table
CREATE TABLE IF NOT EXISTS screentest_history (
    id BIGSERIAL PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    
    -- Entity identification
    orchestration_id BIGINT NOT NULL,
    phase_number INTEGER,
    group_id VARCHAR(255),
    hostname VARCHAR(255),  -- hostname for group-level events
    
    -- Entity type for clearer queries
    entity_type screentest_entity_type NOT NULL,
    
    -- Context
    cluster_id VARCHAR(255) NOT NULL,  -- actual cluster identifier (e.g., 'us-east-1')
    test_kind VARCHAR(255) NOT NULL,   -- test name (e.g., 'screen_test_quick_validation')
    
    -- Event details
    event_type screentest_event_type NOT NULL,
    workflow_id VARCHAR(255) NOT NULL,
    run_id VARCHAR(255) NOT NULL,
    
    -- Additional metadata
    tags JSONB DEFAULT '{}'::jsonb
);

-- Indexes for efficient querying
CREATE INDEX idx_screentest_history_orchestration_id ON screentest_history(orchestration_id);
CREATE INDEX idx_screentest_history_phase_number ON screentest_history(phase_number);
CREATE INDEX idx_screentest_history_group_id ON screentest_history(group_id);
CREATE INDEX idx_screentest_history_hostname ON screentest_history(hostname);
CREATE INDEX idx_screentest_history_cluster_id ON screentest_history(cluster_id);
CREATE INDEX idx_screentest_history_event_type ON screentest_history(event_type);
CREATE INDEX idx_screentest_history_entity_type ON screentest_history(entity_type);
CREATE INDEX idx_screentest_history_occurred_at ON screentest_history(occurred_at DESC);
CREATE INDEX idx_screentest_history_hierarchy ON screentest_history(orchestration_id, phase_number, group_id);

---- create above / drop below ----

-- Drop indexes
DROP INDEX IF EXISTS idx_screentest_history_hierarchy;
DROP INDEX IF EXISTS idx_screentest_history_occurred_at;
DROP INDEX IF EXISTS idx_screentest_history_entity_type;
DROP INDEX IF EXISTS idx_screentest_history_event_type;
DROP INDEX IF EXISTS idx_screentest_history_cluster_id;
DROP INDEX IF EXISTS idx_screentest_history_hostname;
DROP INDEX IF EXISTS idx_screentest_history_group_id;
DROP INDEX IF EXISTS idx_screentest_history_phase_number;
DROP INDEX IF EXISTS idx_screentest_history_orchestration_id;

-- Drop table
DROP TABLE IF EXISTS screentest_history;

-- Drop enum types
DROP TYPE IF EXISTS screentest_entity_type;
DROP TYPE IF EXISTS screentest_event_type; 
