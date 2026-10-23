-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
