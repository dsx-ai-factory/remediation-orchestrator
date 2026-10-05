-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add previous_run_id column to track Continue-As-New chains
ALTER TABLE script_workflow_runs
ADD COLUMN previous_run_id TEXT NULL;

-- Create index for efficient chain traversal queries
CREATE INDEX idx_script_workflow_runs_previous_run_id
ON script_workflow_runs(previous_run_id) WHERE previous_run_id IS NOT NULL;

-- Create index to find original runs (where previous_run_id IS NULL) efficiently
CREATE INDEX idx_script_workflow_runs_original_runs
ON script_workflow_runs(workflow_id, previous_run_id) WHERE previous_run_id IS NULL;