-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add optional created_by (user id) to the script_workflow_runs table (identity audit in manual workflows)

ALTER TABLE script_workflow_runs ADD COLUMN IF NOT EXISTS created_by TEXT;

---- create above / drop below ----

ALTER TABLE script_workflow_runs DROP COLUMN IF EXISTS created_by;
