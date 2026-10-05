-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- allocations table stores active resource allocations/claims
CREATE TABLE IF NOT EXISTS allocations (
    id SERIAL PRIMARY KEY,
    pool_name TEXT NOT NULL DEFAULT 'default',
    workflow_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    count INT NOT NULL,
    reserved INT NOT NULL DEFAULT 0,
    metadata JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ
);

-- Index for finding allocations by workflow
CREATE INDEX IF NOT EXISTS idx_allocations_workflow ON allocations (workflow_id, run_id);

-- Index for finding allocations by pool
CREATE INDEX IF NOT EXISTS idx_allocations_pool ON allocations (pool_name);

-- Index for cleanup of expired allocations
CREATE INDEX IF NOT EXISTS idx_allocations_expires_at ON allocations (expires_at) WHERE expires_at IS NOT NULL;

---- create above / drop below ----

DROP TABLE IF EXISTS allocations; 