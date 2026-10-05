-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add indexes for screentest history bridge queries
--
-- The DCA-6851 changes introduced queries that join screentest_history and
-- screentest_runs on run_id and workflow_id respectively. These indexes
-- support the history bridge queries used in GetTests and
-- GetSummariesForWorkflow methods.
--
-- Without these indexes, queries perform sequential scans on every page load
-- of the failures and status pages.

CREATE INDEX IF NOT EXISTS idx_screentest_history_run_id ON screentest_history(run_id);
CREATE INDEX IF NOT EXISTS idx_screentest_runs_workflow_id ON screentest_runs(workflow_id);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_runs_workflow_id;
DROP INDEX IF EXISTS idx_screentest_history_run_id;
