-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Drop the redundant duration_seconds column
-- Duration can be computed from start_time and end_time
ALTER TABLE screentest_run_results DROP COLUMN IF EXISTS duration_seconds;

---- create above / drop below ----

-- Rollback: re-add the column
ALTER TABLE screentest_run_results ADD COLUMN duration_seconds NUMERIC;
