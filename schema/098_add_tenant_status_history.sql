-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Tracks tenant status transitions for the status change history on the detail page.
CREATE TABLE IF NOT EXISTS tenant_status_history (
    id bigserial PRIMARY KEY,
    tenant_uuid uuid NOT NULL REFERENCES tenants(uuid),
    status tenant_status NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by text
);

CREATE INDEX idx_tenant_status_history_tenant ON tenant_status_history(tenant_uuid, created_at DESC);

---- create above / drop below ----

DROP INDEX idx_tenant_status_history_tenant;
DROP TABLE tenant_status_history;
