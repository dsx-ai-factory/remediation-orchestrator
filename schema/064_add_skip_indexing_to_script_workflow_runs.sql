-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add skip_indexing column to script_workflow_runs
-- When TRUE, the automatic indexer will skip this workflow run.
-- Manual re-indexing from the UI will still work regardless of this flag.
-- This is useful for high-frequency internal workflows (e.g., noderegistry populator)
-- that don't need to appear in the workflow runs dashboard.

ALTER TABLE script_workflow_runs
ADD COLUMN IF NOT EXISTS skip_indexing BOOLEAN NOT NULL DEFAULT FALSE;

-- Add index for efficient filtering during indexer queries
CREATE INDEX IF NOT EXISTS idx_script_workflow_runs_skip_indexing 
ON script_workflow_runs(skip_indexing) 
WHERE skip_indexing = FALSE;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_script_workflow_runs_skip_indexing;
ALTER TABLE script_workflow_runs DROP COLUMN IF EXISTS skip_indexing;


