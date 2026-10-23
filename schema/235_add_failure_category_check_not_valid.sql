-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Constrain failure_category on screentest_test_failures to the canonical taxonomy,
-- NOT VALID. One constraint per committed migration; rationale in 234.
-- Backfill: 233. Validation: 238.

SET LOCAL lock_timeout = '5s';

ALTER TABLE screentest_test_failures
    ADD CONSTRAINT screentest_test_failures_failure_category_check
    CHECK (failure_category IS NULL OR failure_category IN
        ('GPU', 'NETWORK', 'MEMORY', 'HEALTH', 'INFRASTRUCTURE', 'SOFTWARE', 'UNKNOWN'))
    NOT VALID;

---- create above / drop below ----

ALTER TABLE screentest_test_failures
    DROP CONSTRAINT IF EXISTS screentest_test_failures_failure_category_check;
