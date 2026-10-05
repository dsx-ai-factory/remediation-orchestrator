-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Drop FK constraint from screentest_run_summaries.run_id
-- 
-- The run_id column will now store child validation workflow Temporal RunIDs,
-- not the parent orchestration's run_id. This allows storing run IDs that 
-- don't exist in screentest_runs table.
--
-- We KEEP the UNIQUE constraint because:
-- 1. Each child workflow has a unique Temporal RunID
-- 2. The ON CONFLICT (run_id) upsert logic depends on it
--
-- Context (parent_run_id, phase, group) will be derived via JOIN to 
-- screentest_history in a future MR once the history bug is fixed.

ALTER TABLE screentest_run_summaries
    DROP CONSTRAINT screentest_run_summaries_run_id_fkey;

---- create above / drop below ----

-- Rollback: restore FK constraint
ALTER TABLE screentest_run_summaries
    ADD CONSTRAINT screentest_run_summaries_run_id_fkey 
    FOREIGN KEY (run_id) REFERENCES screentest_runs(run_id) ON DELETE CASCADE;
