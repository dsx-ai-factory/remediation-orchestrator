-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

alter table tenants
    add column cluster_name text,
    add column csp text,
    add column onboarding_selected_modules text[] not null default '{}';

---- create above / drop below ----

alter table tenants
    drop column if exists onboarding_selected_modules,
    drop column if exists csp,
    drop column if exists cluster_name;
