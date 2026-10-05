-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE screentest_node_group_runs
    DROP CONSTRAINT IF EXISTS uq_screentest_node_group_runs_phase_group;

ALTER TABLE screentest_node_group_runs
    ADD CONSTRAINT uq_screentest_node_group_runs_phase_group
    UNIQUE (phase_run_id, group_id);

---- create above / drop below ----

ALTER TABLE screentest_node_group_runs
    DROP CONSTRAINT IF EXISTS uq_screentest_node_group_runs_phase_group;
