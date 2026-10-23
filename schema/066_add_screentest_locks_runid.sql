-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE screentest_node_locks ADD COLUMN run_id TEXT;

---- create above / drop below ----

ALTER TABLE screentest_node_locks DROP COLUMN run_id;