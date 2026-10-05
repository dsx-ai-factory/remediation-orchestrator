-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Knowledge Graph: Temporal storage for module facts with implicit linkage
-- Facts are versioned data points from modules (slurm, gcp, screening, etc.)
-- Nodes are implicit entities formed by shared properties across facts

-- Enable btree_gist extension for temporal exclusion constraints
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- Main facts table with temporal validity
CREATE TABLE knowledgegraph_facts (
    fact_id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    system TEXT NOT NULL,      -- Module that emitted this fact (e.g. "slurm", "gcp")
    system_key TEXT NOT NULL,  -- System-specific unique identifier for the fact
    valid_at TSTZRANGE NOT NULL DEFAULT TSTZRANGE(NOW(), NULL) -- Temporal validity range
);

-- Queryable properties for filtering and linkage
-- Properties link facts across systems and enable filtering
-- Examples: hostname, serial, gcp_instance_id, slurm_state, slurm_reservation
CREATE TABLE knowledgegraph_properties (
    fact_id BIGINT NOT NULL REFERENCES knowledgegraph_facts(fact_id) ON DELETE CASCADE,
    prop_type TEXT NOT NULL,   -- Type of property (e.g., "hostname", "serial", "slurm_state")
    prop_value TEXT NOT NULL,  -- Value of the property
    PRIMARY KEY (fact_id, prop_type, prop_value)
);

-- Indexes for efficient temporal and linkage queries
CREATE INDEX idx_kg_facts_valid ON knowledgegraph_facts USING GIST (valid_at);
CREATE INDEX idx_kg_facts_system_key ON knowledgegraph_facts (system, system_key);
CREATE INDEX idx_kg_properties_lookup ON knowledgegraph_properties (prop_type, prop_value);
CREATE INDEX idx_kg_properties_fact ON knowledgegraph_properties (fact_id);

-- Prevent overlapping temporal ranges for the same (system, system_key)
-- This ensures clean versioning: each fact version has non-overlapping validity
-- DEFERRABLE allows the constraint to be checked at commit time, which is necessary
-- for the update pattern: close old range, insert new range in same transaction
ALTER TABLE knowledgegraph_facts ADD CONSTRAINT no_overlapping_ranges
EXCLUDE USING GIST (
    system WITH =,
    system_key WITH =,
    valid_at WITH &&
) DEFERRABLE INITIALLY DEFERRED;


---- create above / drop below ----


DROP TABLE IF EXISTS knowledgegraph_properties;
DROP TABLE IF EXISTS knowledgegraph_facts;
