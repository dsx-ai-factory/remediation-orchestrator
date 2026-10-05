-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

alter table kubernetes_nodes
    add column provider_id text,
    add column boot_id text,
    add column ready_status text;

---- create above / drop below ----

alter table kubernetes_nodes
    drop column if exists ready_status,
    drop column if exists boot_id,
    drop column if exists provider_id;
