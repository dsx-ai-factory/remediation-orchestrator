-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- RESET marks a node's pipeline state being reset. Unlike other transition types it is
-- not emitted by a pipeline run; it is written by pipeline_reset_domain and carries its
-- own scope (see migration 186), with a NULL pipeline_run_id.
ALTER TYPE screentest_pipeline_node_transition_type
    ADD VALUE IF NOT EXISTS 'RESET';

---- create above / drop below ----

SELECT 'NOOP'; -- An added enum value cannot be removed
