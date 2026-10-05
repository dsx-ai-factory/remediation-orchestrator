-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Create the screentest runs table
CREATE TABLE IF NOT EXISTS screentest_runs (
    workflow_id TEXT NOT NULL,
    run_id TEXT NOT NULL primary key,

    script_name TEXT NOT NULL,
    entrypoint_name TEXT NOT NULL,
    node_selection JSONB NOT NULL,
    max_parallel_tests INTEGER NOT NULL,
    fixed_phase_configs JSONB,
    sieve_config JSONB,
    launch_args JSONB,
    tags TEXT[] DEFAULT ARRAY[]::TEXT[],

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

---- create above / drop below ----

-- Drop table
DROP TABLE IF EXISTS screentest_runs;
