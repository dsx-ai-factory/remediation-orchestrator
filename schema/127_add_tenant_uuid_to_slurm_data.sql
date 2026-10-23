-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE slurm_nodes ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE slurm_nodes ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE slurm_reservations ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE slurm_reservations ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE slurm_partitions ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE slurm_partitions ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE slurm_nodes_reservations ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE slurm_nodes_reservations ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE slurm_nodes_partitions ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE slurm_nodes_partitions ALTER COLUMN tenant_uuid SET NOT NULL;

---- create above / drop below ----

ALTER TABLE slurm_nodes_partitions ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE slurm_nodes_partitions DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE slurm_nodes_reservations ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE slurm_nodes_reservations DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE slurm_partitions ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE slurm_partitions DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE slurm_reservations ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE slurm_reservations DROP COLUMN IF EXISTS tenant_uuid;

ALTER TABLE slurm_nodes ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE slurm_nodes DROP COLUMN IF EXISTS tenant_uuid;
