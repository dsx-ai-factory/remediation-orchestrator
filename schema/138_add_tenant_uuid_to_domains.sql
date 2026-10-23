-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE domains ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE domains ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE domains DROP CONSTRAINT IF EXISTS pk_domains;
ALTER TABLE domains ADD CONSTRAINT pk_domains PRIMARY KEY (tenant_uuid, cluster_id, name);

---- create above / drop below ----

ALTER TABLE domains DROP CONSTRAINT IF EXISTS pk_domains;
ALTER TABLE domains ADD CONSTRAINT pk_domains PRIMARY KEY (cluster_id, name);

ALTER TABLE domains ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE domains DROP COLUMN IF EXISTS tenant_uuid;
