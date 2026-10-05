-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
