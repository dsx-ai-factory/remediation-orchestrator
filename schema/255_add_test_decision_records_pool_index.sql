-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- The testresultstore read API lists a tenant's records newest first, optionally narrowed
-- to the pools their tests ran on, by name.
--
-- Partial: a record need not name its pool, and a list never filters for its absence.
-- A failed concurrent build leaves an invalid same-name index that IF NOT EXISTS would
-- accept, so it is dropped first to make retries converge.
DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_pool;

CREATE INDEX CONCURRENTLY idx_test_decision_records_tenant_pool
    ON test_decision_records (tenant_uuid, pool_name, created_at DESC)
    WHERE pool_name IS NOT NULL;

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_pool;
