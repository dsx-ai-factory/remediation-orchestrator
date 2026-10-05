-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- This is going to replace the "entrypoints" table eventually.
create table entrypoints_table(
    id uuid primary key default gen_random_uuid(),
    entrypoint_type text not null,
    script_id uuid not null references scripts(id),
    unique (entrypoint_type, script_id)
);

---- create above / drop below ----

drop table entrypoints_table;
