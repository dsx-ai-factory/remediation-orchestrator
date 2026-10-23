-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE IF NOT EXISTS kv_stores (
    id          UUID        NOT NULL DEFAULT gen_random_uuid(),
    tenant_uuid UUID        NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001',
    collection  TEXT        NOT NULL,
    key         TEXT        NOT NULL,
    value       JSONB       NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (id),
    -- The natural key stays unique; set() upserts against this constraint.
    UNIQUE (tenant_uuid, collection, key)
);

-- text_pattern_ops lets prefix listing use an index range under non-C collations.
CREATE INDEX IF NOT EXISTS kv_stores_prefix_idx
    ON kv_stores (tenant_uuid, collection, key text_pattern_ops);

---- create above / drop below ----

DROP TABLE IF EXISTS kv_stores;
