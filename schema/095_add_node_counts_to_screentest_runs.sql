-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE screentest_runs
    ADD COLUMN IF NOT EXISTS passed_node_count INTEGER,
    ADD COLUMN IF NOT EXISTS failed_node_count INTEGER;

---- create above / drop below ----

ALTER TABLE screentest_runs
    DROP COLUMN IF EXISTS passed_node_count,
    DROP COLUMN IF EXISTS failed_node_count;
