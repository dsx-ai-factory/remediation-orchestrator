-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_attribute
        WHERE attrelid = 'knowledgegraph_facts'::regclass
          AND attname = 'tenant_uuid'
          AND NOT attisdropped
          AND NOT attnotnull
    ) THEN
        IF NOT EXISTS (
            SELECT 1
            FROM pg_constraint
            WHERE conname = 'knowledgegraph_facts_tenant_uuid_not_null'
              AND conrelid = 'knowledgegraph_facts'::regclass
        ) THEN
            -- Deployed databases that recorded the lightweight 160 already have
            -- the tenant column and index; install only the missed invariant.
            ALTER TABLE knowledgegraph_facts
                ADD CONSTRAINT knowledgegraph_facts_tenant_uuid_not_null
                CHECK (tenant_uuid IS NOT NULL) NOT VALID;
        END IF;
    END IF;
END $$;

---- create above / drop below ----

ALTER TABLE knowledgegraph_facts DROP CONSTRAINT IF EXISTS knowledgegraph_facts_tenant_uuid_not_null;
