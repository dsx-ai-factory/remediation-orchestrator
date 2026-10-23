-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table tenants
    add column cluster_name text,
    add column csp text,
    add column onboarding_selected_modules text[] not null default '{}';

---- create above / drop below ----

alter table tenants
    drop column if exists onboarding_selected_modules,
    drop column if exists csp,
    drop column if exists cluster_name;
