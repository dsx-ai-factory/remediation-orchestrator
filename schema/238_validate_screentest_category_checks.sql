-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Validate the NOT VALID taxonomy CHECKs defined in migrations 234-237. VALIDATE
-- scans under SHARE UPDATE EXCLUSIVE, so concurrent reads and writes proceed.
--
-- Repeat 233's guarded backfills immediately before validation so a lowercase
-- write committed while a column's constraint is not yet active cannot make
-- validation and subsequent startups fail. Each constraint closes that window
-- for its column.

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

ALTER TABLE screentest_failure_classifications
    VALIDATE CONSTRAINT screentest_failure_classifications_shadow_category_check;
ALTER TABLE screentest_test_failures
    VALIDATE CONSTRAINT screentest_test_failures_failure_category_check;
ALTER TABLE screentest_classification_corrections
    VALIDATE CONSTRAINT screentest_corrections_original_category_check;
ALTER TABLE screentest_classification_correction_history
    VALIDATE CONSTRAINT screentest_correction_history_original_category_check;

---- create above / drop below ----

-- Intentionally empty: validation remains in place when returning to 237;
-- constraint removal belongs to each add-migration's down. Precedent: 168.
