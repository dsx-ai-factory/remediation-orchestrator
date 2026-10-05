-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
