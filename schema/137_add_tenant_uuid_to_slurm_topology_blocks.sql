-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE slurm_topology_blocks ADD COLUMN IF NOT EXISTS tenant_uuid uuid DEFAULT '00000000-0000-0000-0000-000000000001';
ALTER TABLE slurm_topology_blocks ALTER COLUMN tenant_uuid SET NOT NULL;

ALTER TABLE slurm_topology_blocks DROP CONSTRAINT IF EXISTS pk_slurm_topology;
ALTER TABLE slurm_topology_blocks ADD CONSTRAINT pk_slurm_topology PRIMARY KEY (tenant_uuid, cluster_id, index);

DROP INDEX IF EXISTS idx_slurm_topology_cluster_id;

---- create above / drop below ----

ALTER TABLE slurm_topology_blocks DROP CONSTRAINT IF EXISTS pk_slurm_topology;
ALTER TABLE slurm_topology_blocks ADD CONSTRAINT pk_slurm_topology PRIMARY KEY (cluster_id, index);

CREATE INDEX idx_slurm_topology_cluster_id ON slurm_topology_blocks(cluster_id);

ALTER TABLE slurm_topology_blocks ALTER COLUMN tenant_uuid DROP DEFAULT;
ALTER TABLE slurm_topology_blocks DROP COLUMN IF EXISTS tenant_uuid;
