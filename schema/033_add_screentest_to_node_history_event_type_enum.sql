-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TYPE node_history_event_type
    ADD VALUE IF NOT EXISTS 'SCREENTEST' AFTER 'GPURTM_FAILURE_PREDICTED';

---- create above / drop below ----

SELECT 'NOOP'; -- An added value cannot be removed 