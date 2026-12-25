-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE screentest_pipeline_requests (
    tenant_uuid UUID NOT NULL,
    request_id UUID NOT NULL,
    sequence BIGINT GENERATED ALWAYS AS IDENTITY,
    script_name TEXT NOT NULL,
    entrypoint_name TEXT NOT NULL,
    pipeline TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind ~ '[^[:space:]]'),
    payload JSONB NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    requested_by TEXT NOT NULL CHECK (requested_by ~ '[^[:space:]]'),
    requested_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'applied', 'failed')),
    processed_at TIMESTAMPTZ,
    processing_run_id BIGINT,
    result JSONB CHECK (jsonb_typeof(result) = 'object'),
    failure_reason TEXT,
    PRIMARY KEY (tenant_uuid, request_id),
    FOREIGN KEY (tenant_uuid, processing_run_id) REFERENCES screentest_pipeline_runs(tenant_uuid, id),
    -- Reset markers distinguish requests by scope and time, even across phases.
    UNIQUE (tenant_uuid, script_name, entrypoint_name, requested_at),
    CHECK ((status = 'pending') = (processed_at IS NULL)),
    CHECK ((status = 'pending') = (processing_run_id IS NULL)),
    CHECK ((status = 'applied') = (result IS NOT NULL)),
    CHECK ((status = 'failed') = (failure_reason IS NOT NULL)),
    CHECK (failure_reason ~ '[^[:space:]]')
);

CREATE INDEX idx_screentest_pending_pipeline_requests
    ON screentest_pipeline_requests (tenant_uuid, script_name, entrypoint_name, sequence)
    WHERE status = 'pending';

---- create above / drop below ----

DROP TABLE screentest_pipeline_requests;
