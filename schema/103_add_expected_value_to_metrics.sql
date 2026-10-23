-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE screentest_run_result_metrics
    ADD COLUMN IF NOT EXISTS expected_value DOUBLE PRECISION;  -- NULL when no pass_criteria.expected

---- create above / drop below ----

ALTER TABLE screentest_run_result_metrics
    DROP COLUMN IF EXISTS expected_value;
