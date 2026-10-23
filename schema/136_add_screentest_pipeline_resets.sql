-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE IF NOT EXISTS screentest_pipeline_resets (
    id                 UUID        NOT NULL DEFAULT gen_random_uuid(),
    tenant_uuid        UUID        NOT NULL,
    script_name        TEXT        NOT NULL,
    entrypoint_name    TEXT        NOT NULL,
    datacenter_node_id TEXT        NOT NULL,
    created_by         TEXT        NOT NULL CHECK (created_by <> ''),
    reset_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (id, tenant_uuid)
);

CREATE INDEX IF NOT EXISTS screentest_pipeline_resets_lookup_idx
    ON screentest_pipeline_resets (tenant_uuid, script_name, entrypoint_name, datacenter_node_id, reset_at DESC);

---- create above / drop below ----

DROP TABLE IF EXISTS screentest_pipeline_resets;
