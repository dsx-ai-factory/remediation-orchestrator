-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
        ALTER TABLE knowledgegraph_facts VALIDATE CONSTRAINT knowledgegraph_facts_tenant_uuid_not_null;
        ALTER TABLE knowledgegraph_facts ALTER COLUMN tenant_uuid SET NOT NULL;
        ALTER TABLE knowledgegraph_facts DROP CONSTRAINT IF EXISTS knowledgegraph_facts_tenant_uuid_not_null;
    END IF;
END $$;

---- create above / drop below ----
