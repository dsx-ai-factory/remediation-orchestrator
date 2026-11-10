-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- The circuit breaker check counts one workflow's events inside its interval
-- while it holds that workflow's lock. The created_at index made it read every
-- workflow's events in the interval and filter them afterwards.
DROP INDEX CONCURRENTLY IF EXISTS idx_circuit_breaker_events_workflow_created_at;

CREATE INDEX CONCURRENTLY idx_circuit_breaker_events_workflow_created_at
    ON circuit_breaker_events (tenant_uuid, script_name, workflow_name, created_at);

-- That count was the only reader of the created_at index, and every query on
-- the table filters by tenant_uuid, which leads the new index.
DROP INDEX CONCURRENTLY IF EXISTS idx_circuit_breaker_events_created_at;

DROP INDEX CONCURRENTLY IF EXISTS idx_circuit_breaker_events_tenant_uuid;

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_circuit_breaker_events_created_at;

CREATE INDEX CONCURRENTLY idx_circuit_breaker_events_created_at
    ON circuit_breaker_events (created_at);

DROP INDEX CONCURRENTLY IF EXISTS idx_circuit_breaker_events_tenant_uuid;

CREATE INDEX CONCURRENTLY idx_circuit_breaker_events_tenant_uuid
    ON circuit_breaker_events (tenant_uuid);

DROP INDEX CONCURRENTLY IF EXISTS idx_circuit_breaker_events_workflow_created_at;
