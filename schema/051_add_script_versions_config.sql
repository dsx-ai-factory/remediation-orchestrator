-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add blue-green deployment support for scripts
-- This enables gradual rollout of new script versions with traffic splitting

CREATE TYPE script_version_designation AS ENUM ('stable', 'latest');

-- Create version configuration table
-- Uses script_id as primary key (each script version has a unique ID)
-- Denormalizes script_name for query performance and unique constraints
CREATE TABLE IF NOT EXISTS script_versions_config (
    script_id UUID PRIMARY KEY REFERENCES scripts(id) ON DELETE CASCADE,  -- Ensures script_id uniqueness
    script_name TEXT NOT NULL, -- Denormalized for query performance and constraints
    
    -- Version designation
    designation script_version_designation NOT NULL,
    
    -- Traffic distribution (0-100)
    traffic_percentage INT NOT NULL DEFAULT 0,
    
    -- Audit metadata
    updated_by TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    
    -- Validate percentage range
    CONSTRAINT valid_percentage CHECK (traffic_percentage >= 0 AND traffic_percentage <= 100),
    CONSTRAINT unique_designation UNIQUE (script_name, designation)
);

-- Regular indexes for queries
CREATE INDEX idx_script_versions_config_script_name ON script_versions_config(script_name);

-- Auto-insert all existing scripts as latest with 100% traffic
INSERT INTO script_versions_config (script_id, script_name, designation, traffic_percentage, updated_by)
SELECT 
    s.id,
    s.name,
    'latest',
    100,
    'system'
FROM (
    SELECT DISTINCT ON (name)
        id, name
    FROM scripts
    WHERE archived_at IS NULL
    ORDER BY name, created_at DESC
) s
ON CONFLICT (script_id) DO NOTHING;

---- create above / drop below ----

-- Drop indexes
DROP INDEX IF EXISTS idx_script_versions_config_script_name;

-- Drop table
DROP TABLE IF EXISTS script_versions_config;

-- Drop type
DROP TYPE IF EXISTS script_version_designation;
