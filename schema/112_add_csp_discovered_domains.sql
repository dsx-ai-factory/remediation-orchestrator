-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

DO $$ BEGIN
    CREATE TYPE csp_discovered_domain_provider AS ENUM ('gcp', 'oci', 'aws');
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DO $$ BEGIN
    CREATE TYPE csp_discovered_domain_health_status AS ENUM ('HEALTHY', 'UNHEALTHY', 'UNKNOWN');
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

CREATE TABLE IF NOT EXISTS csp_discovered_domain_snapshots (
    id                BIGSERIAL PRIMARY KEY,
    provider          csp_discovered_domain_provider NOT NULL,
    account_id        TEXT NOT NULL,
    snapshot_time     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    total_domains     INT NOT NULL CHECK (total_domains >= 0),
    available_domains INT NOT NULL CHECK (available_domains >= 0),
    in_use_domains    INT NOT NULL CHECK (in_use_domains >= 0)
);

CREATE INDEX IF NOT EXISTS idx_csp_discovered_domain_snapshots_time
    ON csp_discovered_domain_snapshots(provider, snapshot_time DESC);

CREATE TABLE IF NOT EXISTS csp_discovered_domains (
    id             BIGSERIAL PRIMARY KEY,
    provider       csp_discovered_domain_provider NOT NULL,
    resource_id    TEXT NOT NULL,
    host_count     INT NOT NULL CHECK (host_count >= 0),
    in_use_count   INT NOT NULL CHECK (in_use_count >= 0),
    health_status  csp_discovered_domain_health_status NOT NULL DEFAULT 'UNKNOWN',
    metadata       JSONB NOT NULL DEFAULT '{}',
    first_seen_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    disappeared_at TIMESTAMPTZ,
    UNIQUE (provider, resource_id)
);

CREATE INDEX IF NOT EXISTS idx_csp_discovered_domains_active
    ON csp_discovered_domains(provider)
    WHERE disappeared_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_csp_discovered_domains_available
    ON csp_discovered_domains(provider)
    WHERE disappeared_at IS NULL AND host_count > 0 AND in_use_count = 0;

---- create above / drop below ----

DROP INDEX IF EXISTS idx_csp_discovered_domains_available;
DROP INDEX IF EXISTS idx_csp_discovered_domains_active;
DROP TABLE IF EXISTS csp_discovered_domains;
DROP INDEX IF EXISTS idx_csp_discovered_domain_snapshots_time;
DROP TABLE IF EXISTS csp_discovered_domain_snapshots;
DROP TYPE IF EXISTS csp_discovered_domain_health_status CASCADE;
DROP TYPE IF EXISTS csp_discovered_domain_provider CASCADE;
