-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE screentestfact_runs (
    tenant_uuid UUID NOT NULL,
    id UUID NOT NULL,
    request_id UUID,
    options JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    callback_workflow_id TEXT NOT NULL,
    workflow_id TEXT NOT NULL,
    run_id TEXT,
    script_id UUID,
    test_workflow_id TEXT,
    test_run_id TEXT,
    status TEXT NOT NULL DEFAULT 'NOT_STARTED'
        CHECK (status IN ('NOT_STARTED', 'RUNNING', 'COMPLETED', 'FAILED', 'CANCELED')),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    outcome JSONB,
    error TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (tenant_uuid, id),
    UNIQUE (tenant_uuid, workflow_id),
    UNIQUE (tenant_uuid, callback_workflow_id),
    FOREIGN KEY (tenant_uuid, request_id)
        REFERENCES screentestfact_requests (tenant_uuid, request_id)
);

CREATE INDEX screentestfact_runs_by_request
    ON screentestfact_runs (tenant_uuid, request_id, created_at);

---- create above / drop below ----

DROP TABLE screentestfact_runs;
