-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Constrain shadow_agent_category to the canonical taxonomy, NOT VALID so the
-- ACCESS EXCLUSIVE lock is metadata-only while new off-taxonomy writes are
-- already rejected. One constraint per committed migration: correction writes
-- and cascading result deletes lock these four tables in different orders, so
-- a transaction holding several ACCESS EXCLUSIVE locks could deadlock with
-- any of them; a single-lock transaction cannot. The lock_timeout bounds the
-- wait behind in-flight writers; on timeout the next startup retries.
-- Backfill: 233. Validation: 238. Taxonomy restated in Go
-- (classification_corrections.go) and Starlark; the migration test asserts
-- every Go category against every constrained column.

SET LOCAL lock_timeout = '5s';

ALTER TABLE screentest_failure_classifications
    ADD CONSTRAINT screentest_failure_classifications_shadow_category_check
    CHECK (shadow_agent_category IS NULL OR shadow_agent_category IN
        ('GPU', 'NETWORK', 'MEMORY', 'HEALTH', 'INFRASTRUCTURE', 'SOFTWARE', 'UNKNOWN'))
    NOT VALID;

---- create above / drop below ----

ALTER TABLE screentest_failure_classifications
    DROP CONSTRAINT IF EXISTS screentest_failure_classifications_shadow_category_check;
