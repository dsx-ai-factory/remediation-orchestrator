-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE maestro_agent_sessions (
    id                 UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_uuid        UUID        NOT NULL REFERENCES tenants(uuid) ON DELETE CASCADE,
    site_id            TEXT        NOT NULL CHECK (site_id <> ''),
    agent_instance_id  TEXT        NOT NULL CHECK (agent_instance_id <> ''),
    session_id         UUID        NOT NULL UNIQUE,
    owner_replica      TEXT        NOT NULL CHECK (owner_replica <> ''),
    session_generation BIGINT      NOT NULL CHECK (session_generation > 0),
    lease_expires_at   TIMESTAMPTZ NOT NULL,
    connected_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_uuid, site_id)
);

-- Replica routing and stale-session cleanup both start from the current owner.
CREATE INDEX maestro_agent_sessions_owner_lease_idx
    ON maestro_agent_sessions (owner_replica, lease_expires_at);

---- create above / drop below ----

DROP TABLE IF EXISTS maestro_agent_sessions;
