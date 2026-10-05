-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Create workflows table to track workflow functions and their configuration
-- This separates workflows (business logic) from entrypoints (triggers)
CREATE TABLE IF NOT EXISTS workflows (
    script_name TEXT NOT NULL,
    workflow_name TEXT NOT NULL,
    disabled_at TIMESTAMPTZ NULL,
    -- template values for circuit breaker
    circuit_breaker_threshold INT NULL,
    circuit_breaker_interval_ns BIGINT NULL, -- nanoseconds
    circuit_breaker_auto_reset BOOLEAN NOT NULL DEFAULT TRUE,
    -- concurrency limit
    max_concurrency INT NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (script_name, workflow_name)
);

CREATE INDEX IF NOT EXISTS idx_workflows_disabled_at ON workflows (disabled_at);
CREATE INDEX IF NOT EXISTS idx_workflows_script_name ON workflows (script_name);

---- create above / drop below ----

DROP TABLE IF EXISTS workflows;
