-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

create table workflow_signals(
    id uuid primary key default gen_random_uuid(),
    workflow_id text not null,
    run_id text null,
    kind text not null,
    metadata jsonb,
    created_at timestamptz not null default now()
);

create index workflow_signals_kind on workflow_signals (kind);

---- create above / drop below ----

drop table workflow_signals;
