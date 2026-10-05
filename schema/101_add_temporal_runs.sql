-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE IF NOT EXISTS temporal_runs (
    workflow_id        TEXT NOT NULL,
    run_id             TEXT NOT NULL,
    workflow_type      TEXT NOT NULL,
    status             TEXT NOT NULL,
    started_at         TIMESTAMPTZ NOT NULL,
    completed_at       TIMESTAMPTZ NULL,
    last_analyzed_at   TIMESTAMPTZ NULL,
    indexed_by_version INT NOT NULL DEFAULT 0,
    indexing_error     TEXT NULL,
    indexing_retries   INT NOT NULL DEFAULT 0,
    parent_workflow_id TEXT NULL,
    parent_run_id      TEXT NULL,
    previous_run_id    TEXT NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workflow_id, run_id)
);

-- Covers the primary GetRunsToIndex/CountPendingIndexing query: WHERE workflow_type = ? ... ORDER BY last_analyzed_at ASC NULLS FIRST
CREATE INDEX IF NOT EXISTS idx_temporal_runs_workflow_type_analyzed ON temporal_runs(workflow_type, last_analyzed_at ASC NULLS FIRST);

-- Supports cleanup/retention queries by age
CREATE INDEX IF NOT EXISTS idx_temporal_runs_created_at ON temporal_runs(created_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_temporal_runs_created_at;
DROP INDEX IF EXISTS idx_temporal_runs_workflow_type_analyzed;
DROP TABLE IF EXISTS temporal_runs;
