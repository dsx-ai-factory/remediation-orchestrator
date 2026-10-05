-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
