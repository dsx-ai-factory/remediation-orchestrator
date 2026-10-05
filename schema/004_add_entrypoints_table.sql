-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- UNUSED
-- Replaced by entrypoints_table in 008_add_entrypoints.sql.

create table entrypoints(
    id text primary key,
    script text not null,
    workflow text not null,
    entrypoint_type text not null,
    args jsonb,
    opts jsonb
);

---- create above / drop below ----

drop table entrypoints;
