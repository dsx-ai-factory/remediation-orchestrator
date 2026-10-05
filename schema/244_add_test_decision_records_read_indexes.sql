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

-- The testresultstore read API lists a tenant's records newest first by when they were
-- received, optionally narrowed to a correlation_id or to the producing framework's run_id.
-- A lookup by record_id uses the table's unique index.
--
-- Failed concurrent builds leave an invalid same-name index that IF NOT EXISTS would
-- accept, so each is dropped first to make retries converge.
DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_received;

CREATE INDEX CONCURRENTLY idx_test_decision_records_tenant_received
    ON test_decision_records (tenant_uuid, created_at DESC, id DESC);

-- Partial: a record that does not match its schema may lack the column, and a list never
-- filters for its absence.
DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_correlation;

CREATE INDEX CONCURRENTLY idx_test_decision_records_tenant_correlation
    ON test_decision_records (tenant_uuid, correlation_id, created_at DESC)
    WHERE correlation_id IS NOT NULL;

DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_producer_run;

CREATE INDEX CONCURRENTLY idx_test_decision_records_tenant_producer_run
    ON test_decision_records (tenant_uuid, producer_run_id, created_at DESC)
    WHERE producer_run_id IS NOT NULL;

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_producer_run;

DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_correlation;

DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_tenant_received;
