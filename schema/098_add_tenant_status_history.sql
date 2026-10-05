-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
