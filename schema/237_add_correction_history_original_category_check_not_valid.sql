-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Constrain original_category on screentest_classification_correction_history to the canonical taxonomy,
-- NOT VALID. One constraint per committed migration; rationale in 234.
-- Backfill: 233. Validation: 238.

SET LOCAL lock_timeout = '5s';

ALTER TABLE screentest_classification_correction_history
    ADD CONSTRAINT screentest_correction_history_original_category_check
    CHECK (original_category IS NULL OR original_category IN
        ('GPU', 'NETWORK', 'MEMORY', 'HEALTH', 'INFRASTRUCTURE', 'SOFTWARE', 'UNKNOWN'))
    NOT VALID;

---- create above / drop below ----

ALTER TABLE screentest_classification_correction_history
    DROP CONSTRAINT IF EXISTS screentest_correction_history_original_category_check;
