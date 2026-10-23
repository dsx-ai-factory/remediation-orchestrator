-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

create table kubernetes_nodes (
    id uuid primary key default gen_random_uuid(),

    name text not null,
    cluster_name text not null,
    unschedulable boolean not null default false,
    taints jsonb not null default '{}',
    updated_at timestamptz not null default now(),
    
    unique(name, cluster_name)
);
