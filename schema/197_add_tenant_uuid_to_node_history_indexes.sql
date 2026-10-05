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

-- Failed concurrent builds can leave invalid temporary indexes that
-- IF NOT EXISTS would accept. Rebuild the migration-owned indexes so retries
-- converge while the existing indexes continue serving node_history reads.
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_occurred_at_new;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_event_type_new;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_node_id_new;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id_new;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_hostname_breakfix_id_new;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_cluster_id_new;

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_occurred_at_new
    ON node_history (tenant_uuid, occurred_at, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_event_type_new
    ON node_history (tenant_uuid, event_type, hostname, occurred_at, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_node_id_new
    ON node_history (tenant_uuid, hostname, occurred_at, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_breakfix_id_new
    ON node_history (tenant_uuid, breakfix_id, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_hostname_breakfix_id_new
    ON node_history (tenant_uuid, hostname, breakfix_id, id);

CREATE INDEX CONCURRENTLY idx_node_history_cluster_id_new
    ON node_history (tenant_uuid, cluster_id, hostname, breakfix_id);

DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_occurred_at;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_event_type;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_node_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_hostname_breakfix_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_cluster_id;

ALTER INDEX idx_node_history_occurred_at_new
    RENAME TO idx_node_history_occurred_at;
ALTER INDEX idx_node_history_event_type_new
    RENAME TO idx_node_history_event_type;
ALTER INDEX idx_node_history_node_id_new
    RENAME TO idx_node_history_node_id;
ALTER INDEX idx_node_history_breakfix_id_new
    RENAME TO idx_node_history_breakfix_id;
ALTER INDEX idx_node_history_hostname_breakfix_id_new
    RENAME TO idx_node_history_hostname_breakfix_id;
ALTER INDEX idx_node_history_cluster_id_new
    RENAME TO idx_node_history_cluster_id;

DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_tenant_uuid;

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_occurred_at_old;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_event_type_old;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_node_id_old;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id_old;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_hostname_breakfix_id_old;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_cluster_id_old;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_tenant_uuid_old;

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_occurred_at_old
    ON node_history (occurred_at, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_event_type_old
    ON node_history (event_type, hostname, occurred_at, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_node_id_old
    ON node_history (hostname, occurred_at, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_breakfix_id_old
    ON node_history (breakfix_id, id);

CREATE UNIQUE INDEX CONCURRENTLY idx_node_history_hostname_breakfix_id_old
    ON node_history (hostname, breakfix_id, id);

CREATE INDEX CONCURRENTLY idx_node_history_cluster_id_old
    ON node_history (cluster_id, hostname);

CREATE INDEX CONCURRENTLY idx_node_history_tenant_uuid_old
    ON node_history (tenant_uuid);

DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_occurred_at;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_event_type;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_node_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_breakfix_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_hostname_breakfix_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_cluster_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_node_history_tenant_uuid;

ALTER INDEX idx_node_history_occurred_at_old
    RENAME TO idx_node_history_occurred_at;
ALTER INDEX idx_node_history_event_type_old
    RENAME TO idx_node_history_event_type;
ALTER INDEX idx_node_history_node_id_old
    RENAME TO idx_node_history_node_id;
ALTER INDEX idx_node_history_breakfix_id_old
    RENAME TO idx_node_history_breakfix_id;
ALTER INDEX idx_node_history_hostname_breakfix_id_old
    RENAME TO idx_node_history_hostname_breakfix_id;
ALTER INDEX idx_node_history_cluster_id_old
    RENAME TO idx_node_history_cluster_id;
ALTER INDEX idx_node_history_tenant_uuid_old
    RENAME TO idx_node_history_tenant_uuid;
