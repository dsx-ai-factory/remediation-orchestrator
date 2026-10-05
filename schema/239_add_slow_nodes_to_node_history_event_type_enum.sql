-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- The workload canary hands a slow node to the slow-node pipeline by reserving it rather than
-- draining it, so Slurm holds no reason for it and these records are the only account of the
-- hand-off: which pipeline holds the node, what it waits on, and why it was drained.
--
-- Both workflows already wrote them, but the enum did not list the values, so every read and write
-- was rejected and the pipelines ran with no memory of their own decisions.

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'ROUTED_TO_POOR_PERFORMERS' AFTER 'CHILD_WORKFLOW_COMPLETED';

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'SLOW_NODES_TESTING' AFTER 'ROUTED_TO_POOR_PERFORMERS';

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'SLOW_NODES_RELEASED' AFTER 'SLOW_NODES_TESTING';

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'SLOW_NODES_TEST_FAILED' AFTER 'SLOW_NODES_RELEASED';

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'SLOW_NODES_TEST_DISCARDED' AFTER 'SLOW_NODES_TEST_FAILED';

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'SLOW_NODES_REVIEW_PENDING' AFTER 'SLOW_NODES_TEST_DISCARDED';

---- create above / drop below ----

-- Postgres does not support removing enum values
SELECT 'NOOP'; -- An added value cannot be removed
