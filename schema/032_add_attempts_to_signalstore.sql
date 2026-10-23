-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table workflow_signals
add column first_attempted_at timestamptz default null;

alter table workflow_signals
add column attempts BIGINT default 0;

---- create above / drop below ----

alter table workflow_signals
drop column first_attempted_at;

alter table workflow_signals
drop column attempts;
