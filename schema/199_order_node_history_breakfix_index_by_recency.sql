-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- A failed concurrent build can leave an invalid temporary index. Rebuild it
-- so a migration retry converges while the released index remains available.
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id_new;

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_breakfix_id_new
    ON node_history (tenant_uuid, breakfix_id, occurred_at DESC, id DESC);

DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id;

ALTER INDEX idx_node_history_breakfix_id_new
    RENAME TO idx_node_history_breakfix_id;

---- create above / drop below ----

---- tern: disable-tx ----

-- Rebuild the rollback index so retries converge after a failed concurrent build.
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id_old;

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_breakfix_id_old
    ON node_history (tenant_uuid, breakfix_id, id);

DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id;

ALTER INDEX idx_node_history_breakfix_id_old
    RENAME TO idx_node_history_breakfix_id;
