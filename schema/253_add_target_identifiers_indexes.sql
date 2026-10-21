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

-- Lets the tenant column sit in the same GIN index as the array.
CREATE EXTENSION IF NOT EXISTS btree_gin;

-- Finds a tenant's records and dispatch messages that name any of a unit's identifiers:
-- tenant_uuid = @tenant_uuid AND target_identifiers && ARRAY['SERIAL_NUMBER:123'].
--
-- Failed concurrent builds leave an invalid same-name index that IF NOT EXISTS would
-- accept, so each is dropped first to make retries converge.
DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_target_identifiers;

CREATE INDEX CONCURRENTLY idx_test_decision_records_target_identifiers
    ON test_decision_records USING GIN (tenant_uuid, target_identifiers);

DROP INDEX CONCURRENTLY IF EXISTS idx_test_dispatch_messages_target_identifiers;

CREATE INDEX CONCURRENTLY idx_test_dispatch_messages_target_identifiers
    ON test_dispatch_messages USING GIN (tenant_uuid, target_identifiers);

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_test_dispatch_messages_target_identifiers;

DROP INDEX CONCURRENTLY IF EXISTS idx_test_decision_records_target_identifiers;
