-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE screentest_pipeline_phase_reset_requests (
    tenant_uuid UUID NOT NULL,
    request_id UUID NOT NULL,
    sequence BIGINT GENERATED ALWAYS AS IDENTITY,
    script_name TEXT NOT NULL,
    entrypoint_name TEXT NOT NULL,
    pipeline TEXT NOT NULL,
    phase TEXT NOT NULL,
    domains JSONB NOT NULL CHECK (
        jsonb_array_length(domains) > 0
        AND NOT jsonb_path_exists(domains, '$[*] ? (!exists(@.targets[0].hostname))')
    ),
    requested_by TEXT NOT NULL CHECK (btrim(requested_by) <> ''),
    requested_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'applied', 'rejected')),
    processed_at TIMESTAMPTZ,
    processing_run_id BIGINT,
    phases TEXT[] NOT NULL DEFAULT '{}',
    rejection_reason TEXT,
    PRIMARY KEY (tenant_uuid, request_id),
    FOREIGN KEY (tenant_uuid, processing_run_id) REFERENCES screentest_pipeline_runs(tenant_uuid, id),
    -- Reset markers distinguish requests by scope and time, even across phases.
    UNIQUE (tenant_uuid, script_name, entrypoint_name, requested_at),
    CHECK ((status = 'pending') = (processed_at IS NULL)),
    CHECK ((status = 'pending') = (processing_run_id IS NULL)),
    CHECK ((status = 'applied') = (cardinality(phases) > 0)),
    CHECK ((status = 'rejected') = (rejection_reason IS NOT NULL)),
    CHECK (btrim(rejection_reason) <> '')
);

CREATE INDEX idx_screentest_pending_phase_resets
    ON screentest_pipeline_phase_reset_requests (tenant_uuid, script_name, entrypoint_name, sequence)
    WHERE status = 'pending';

---- create above / drop below ----

DROP TABLE screentest_pipeline_phase_reset_requests;
