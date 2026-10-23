-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'CHILD_WORKFLOW_SCHEDULED' AFTER 'QUARANTINE';

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'CHILD_WORKFLOW_STARTED' AFTER 'CHILD_WORKFLOW_SCHEDULED';

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'CHILD_WORKFLOW_COMPLETED' AFTER 'CHILD_WORKFLOW_STARTED';

---- create above / drop below ----

-- Postgres does not support removing enum values
