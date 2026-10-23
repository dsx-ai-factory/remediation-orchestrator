-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table scripts
add column archived_at timestamptz default null;

---- create above / drop below ----

alter table scripts
drop column archived_at;
