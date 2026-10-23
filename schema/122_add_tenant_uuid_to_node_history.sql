-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add tenant_uuid to node_history table for multitenancy support.
-- PG11+ fast-path: ADD COLUMN with DEFAULT backfills existing rows automatically
-- and prevents concurrent INSERTs from producing NULLs.

ALTER TABLE node_history ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE node_history ALTER COLUMN tenant_uuid SET NOT NULL;

CREATE INDEX IF NOT EXISTS idx_node_history_tenant_uuid ON node_history(tenant_uuid);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_node_history_tenant_uuid;

ALTER TABLE node_history ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE node_history DROP COLUMN tenant_uuid;
