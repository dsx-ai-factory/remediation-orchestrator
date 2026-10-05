-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE INDEX IF NOT EXISTS idx_screentest_run_result_metrics_result_id_summary_id_hostname ON screentest_run_result_metrics(result_id, summary_id, hostname);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_run_result_metrics_result_id_summary_id_hostname;
