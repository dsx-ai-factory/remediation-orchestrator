-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- A stuck tick cannot report itself, so a separate check records each pipeline's health here.
-- NULL marks a pipeline the check has not judged or does not watch.
ALTER TABLE screentest_pipelines
    ADD COLUMN state TEXT,
    ADD COLUMN state_reason TEXT,
    ADD COLUMN state_since TIMESTAMPTZ,
    ADD COLUMN state_checked_at TIMESTAMPTZ;

---- create above / drop below ----

ALTER TABLE screentest_pipelines
    DROP COLUMN state_checked_at,
    DROP COLUMN state_since,
    DROP COLUMN state_reason,
    DROP COLUMN state;
