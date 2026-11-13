-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add history_length to script_workflow_runs: the Temporal history length at the last
-- successful replay of the run, 0 when there is none or when a later attempt failed. The
-- indexer skips the replay of a run whose history still has this length.

ALTER TABLE script_workflow_runs
ADD COLUMN IF NOT EXISTS history_length BIGINT NOT NULL DEFAULT 0;

---- create above / drop below ----

ALTER TABLE script_workflow_runs DROP COLUMN IF EXISTS history_length;
