-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table slurm_nodes 
add column reason_changed_at timestamptz not null default now();

---- create above / drop below ----
alter table slurm_nodes
drop column reason_changed_at;
