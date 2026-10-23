-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table kubernetes_nodes
    add column provider_id text,
    add column boot_id text,
    add column ready_status text;

---- create above / drop below ----

alter table kubernetes_nodes
    drop column if exists ready_status,
    drop column if exists boot_id,
    drop column if exists provider_id;
