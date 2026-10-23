-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE screentest_node_group_runs
    DROP CONSTRAINT IF EXISTS uq_screentest_node_group_runs_phase_group;

ALTER TABLE screentest_node_group_runs
    ADD CONSTRAINT uq_screentest_node_group_runs_phase_group
    UNIQUE (phase_run_id, group_id);

---- create above / drop below ----

ALTER TABLE screentest_node_group_runs
    DROP CONSTRAINT IF EXISTS uq_screentest_node_group_runs_phase_group;
