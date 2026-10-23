-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE screentest_run_result_metrics
    ADD COLUMN IF NOT EXISTS occurred_at TIMESTAMPTZ;

COMMENT ON COLUMN screentest_run_result_metrics.occurred_at IS
    'Derived: test end_time, falling back to root timestamp. Not captured per-metric.';

---- create above / drop below ----

ALTER TABLE screentest_run_result_metrics
    DROP COLUMN IF EXISTS occurred_at;
