-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Refresh table statistics so the planner evaluates the new breakfix index
-- against the current node_history distribution.

ANALYZE public.node_history;

---- create above / drop below ----

-- One-way: planner statistics refresh has no schema rollback.
