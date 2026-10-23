-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE IF NOT EXISTS screentest_pipeline_eligible_node_filters (
    id                         BIGSERIAL   NOT NULL,
    tenant_uuid                UUID        NOT NULL,
    script_name                TEXT        NOT NULL,
    entrypoint_name            TEXT        NOT NULL,
    node_id_filter             TEXT        NOT NULL,
    reason                     TEXT        NOT NULL DEFAULT '',
    created_by                 TEXT        NOT NULL CHECK (created_by <> ''),
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_uuid, id),
    CONSTRAINT chk_screentest_pipeline_eligible_node_filters_selection
        CHECK (node_id_filter <> '')
);

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_eligible_node_filters_lookup
    ON screentest_pipeline_eligible_node_filters (
        tenant_uuid,
        script_name,
        entrypoint_name,
        id DESC
    );

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_pipeline_eligible_node_filters_lookup;
DROP TABLE IF EXISTS screentest_pipeline_eligible_node_filters;
