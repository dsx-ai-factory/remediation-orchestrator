-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table slurm_nodes 
add column stale boolean not null default false;
---- create above / drop below ----
alter table slurm_nodes
drop column stale;
