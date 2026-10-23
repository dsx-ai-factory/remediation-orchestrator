-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
