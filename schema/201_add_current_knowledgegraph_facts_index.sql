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

-- Failed concurrent builds can leave an invalid same-name index that
-- IF NOT EXISTS would accept. Rebuild the migration-owned index so retries
-- converge.
DROP INDEX CONCURRENTLY IF EXISTS idx_kg_facts_current_tenant_system_key;

CREATE INDEX CONCURRENTLY idx_kg_facts_current_tenant_system_key
    ON knowledgegraph_facts (tenant_uuid, system, system_key)
    -- Current facts have an unbounded validity range, so upper(valid_at) is NULL.
    WHERE upper(valid_at) IS NULL;

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_kg_facts_current_tenant_system_key;
