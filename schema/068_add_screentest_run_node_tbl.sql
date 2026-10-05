-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE IF NOT EXISTS screentest_runs_nodes (
    run_id TEXT NOT NULL REFERENCES screentest_runs(run_id) ON DELETE CASCADE,
    hostname TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (run_id, hostname)
);

CREATE INDEX IF NOT EXISTS idx_screentest_runs_nodes_run_id ON screentest_runs_nodes(run_id);
CREATE INDEX IF NOT EXISTS idx_screentest_runs_nodes_hostname ON screentest_runs_nodes(hostname);

---- create above / drop below ----

DROP INDEX idx_screentest_runs_nodes_run_id;
DROP INDEX idx_screentest_runs_nodes_hostname;
DROP TABLE screentest_runs_nodes;
