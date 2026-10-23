-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Drop the redundant duration_seconds column
-- Duration can be computed from start_time and end_time
ALTER TABLE screentest_run_results DROP COLUMN IF EXISTS duration_seconds;

---- create above / drop below ----

-- Rollback: re-add the column
ALTER TABLE screentest_run_results ADD COLUMN duration_seconds NUMERIC;
