-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

create table kubernetes_nodes (
    id uuid primary key default gen_random_uuid(),

    name text not null,
    cluster_name text not null,
    unschedulable boolean not null default false,
    taints jsonb not null default '{}',
    updated_at timestamptz not null default now(),
    
    unique(name, cluster_name)
);
