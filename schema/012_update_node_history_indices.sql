-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Change indices to be based on the occurred_at time, not the created_at time

DROP INDEX idx_node_history_event_type;
DROP INDEX idx_node_history_node_id;

CREATE UNIQUE INDEX idx_node_history_event_type ON node_history (event_type, node_id, occurred_at, id);

CREATE UNIQUE INDEX idx_node_history_node_id ON node_history (node_id, occurred_at, id);

---- create above / drop below ----

DROP INDEX idx_node_history_event_type;
DROP INDEX idx_node_history_node_id;

CREATE UNIQUE INDEX idx_node_history_event_type ON node_history (event_type, node_id, created_at, id);

CREATE UNIQUE INDEX idx_node_history_node_id ON node_history (node_id, created_at, id);
