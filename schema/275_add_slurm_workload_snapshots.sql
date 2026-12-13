-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE slurm_nodes ADD COLUMN scheduler_workload jsonb;

-- A completed read can have no eligible nodes. A node's ordinary
-- updated_at must never advance because of a workload publication.
CREATE TABLE slurm_workload_snapshots (
    tenant_uuid uuid PRIMARY KEY,
    read_at timestamptz NOT NULL
);

---- create above / drop below ----

DROP TABLE slurm_workload_snapshots;
ALTER TABLE slurm_nodes DROP COLUMN scheduler_workload;
