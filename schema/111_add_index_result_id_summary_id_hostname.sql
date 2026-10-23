-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE INDEX IF NOT EXISTS idx_screentest_run_result_metrics_result_id_summary_id_hostname ON screentest_run_result_metrics(result_id, summary_id, hostname);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_run_result_metrics_result_id_summary_id_hostname;
