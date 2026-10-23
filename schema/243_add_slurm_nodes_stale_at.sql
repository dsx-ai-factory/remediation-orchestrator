-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- When a workflow last marked the node stale, so a sync that read Slurm before
-- the mark leaves it stale. Rows marked before this column existed carry NULL.
ALTER TABLE slurm_nodes ADD COLUMN stale_at timestamptz;

---- create above / drop below ----

ALTER TABLE slurm_nodes DROP COLUMN stale_at;
