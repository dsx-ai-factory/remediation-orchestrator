-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE screentestfact_requests (
    tenant_uuid UUID NOT NULL,
    request_id UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    options JSONB NOT NULL,
    fact_published_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_uuid, request_id)
);

---- create above / drop below ----

DROP TABLE screentestfact_requests;
