-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Refresh planner statistics after tenant_uuid was added to node_history with
-- a fast-path default. Existing rows read as the default tenant without a table
-- rewrite, so autoanalyze may not create stats for the new column promptly.

ANALYZE public.node_history;

---- create above / drop below ----

-- One-way: planner statistics refresh has no schema rollback.
