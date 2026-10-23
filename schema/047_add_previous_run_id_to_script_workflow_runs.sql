-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add previous_run_id column to track Continue-As-New chains
ALTER TABLE script_workflow_runs
ADD COLUMN previous_run_id TEXT NULL;

-- Create index for efficient chain traversal queries
CREATE INDEX idx_script_workflow_runs_previous_run_id
ON script_workflow_runs(previous_run_id) WHERE previous_run_id IS NOT NULL;

-- Create index to find original runs (where previous_run_id IS NULL) efficiently
CREATE INDEX idx_script_workflow_runs_original_runs
ON script_workflow_runs(workflow_id, previous_run_id) WHERE previous_run_id IS NULL;