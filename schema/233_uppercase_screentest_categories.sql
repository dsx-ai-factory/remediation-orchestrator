-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Uppercase stored screentest classification categories before the
-- case-sensitive taxonomy constraints become active.
--
-- Migration sequence: 233 backfills, 234-237 each add one CHECK NOT VALID,
-- and 238 repeats the backfill and validates. Each file commits separately so
-- a transaction taking an exclusive lock never also holds backfill row locks
-- or another table's exclusive lock, which could deadlock against classifier
-- writes during a rolling deploy.

UPDATE screentest_test_failures
   SET failure_category = UPPER(failure_category)
 WHERE failure_category IS NOT NULL
   AND failure_category <> UPPER(failure_category);

UPDATE screentest_failure_classifications
   SET shadow_agent_category = UPPER(shadow_agent_category)
 WHERE shadow_agent_category IS NOT NULL
   AND shadow_agent_category <> UPPER(shadow_agent_category);

UPDATE screentest_classification_corrections
   SET original_category = UPPER(original_category)
 WHERE original_category IS NOT NULL
   AND original_category <> UPPER(original_category);

UPDATE screentest_classification_correction_history
   SET original_category = UPPER(original_category)
 WHERE original_category IS NOT NULL
   AND original_category <> UPPER(original_category);

---- create above / drop below ----

-- Intentionally empty: the case backfill is one-way. Case-insensitive readers
-- continue to render the uppercased rows after a rollback.
