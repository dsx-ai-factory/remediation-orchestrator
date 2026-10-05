-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Adds a dedicated parent_host column to agent_runs so the agent list page
-- can show and filter by the parent workflow's host without re-deriving it
-- from parent_workflow_id (which has many shapes across entrypoints).
-- Populated at index time from the parent workflow's "Hostname" Temporal
-- search attribute; rows whose parent isn't node-scoped (REPL launches,
-- non-breakfix entrypoints) stay NULL.

ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS parent_host TEXT NULL;

CREATE INDEX IF NOT EXISTS idx_agent_runs_parent_host ON agent_runs(parent_host) WHERE parent_host IS NOT NULL;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_agent_runs_parent_host;
ALTER TABLE agent_runs DROP COLUMN IF EXISTS parent_host;
