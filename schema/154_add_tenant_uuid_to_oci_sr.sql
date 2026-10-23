-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add tenant_uuid to oci_sr so service request state is tenant scoped.
-- PG11+ fast-path: ADD COLUMN with DEFAULT backfills existing rows automatically
-- and prevents concurrent INSERTs from producing NULLs.

ALTER TABLE oci_sr ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE oci_sr ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE oci_sr DROP CONSTRAINT IF EXISTS oci_sr_pkey;
ALTER TABLE oci_sr ADD PRIMARY KEY (tenant_uuid, sr_key);

ANALYZE public.oci_sr;

---- create above / drop below ----

ALTER TABLE oci_sr DROP CONSTRAINT IF EXISTS oci_sr_pkey;
ALTER TABLE oci_sr ADD PRIMARY KEY (sr_key);

ALTER TABLE oci_sr ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE oci_sr DROP COLUMN IF EXISTS tenant_uuid;
