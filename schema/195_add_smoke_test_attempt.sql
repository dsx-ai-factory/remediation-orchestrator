-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- attempt 0 preserves the legacy Temporal workflow ID for existing rows;
-- newly dispatched rows start at 1 and include the attempt in their ID.
alter table tenant_module_smoke_tests
    add column attempt integer not null default 0,
    add constraint tenant_module_smoke_tests_attempt_nonnegative check (attempt >= 0);

---- create above / drop below ----

alter table tenant_module_smoke_tests
    drop constraint if exists tenant_module_smoke_tests_attempt_nonnegative,
    drop column if exists attempt;
