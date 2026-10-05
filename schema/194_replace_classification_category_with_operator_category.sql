-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Replace the corrections table's derived classification_category with the
-- operator's clean 7-value operator_category.
--
-- classification_category (migration 120) is a lossy 6->3 projection of the
-- override DISPOSITION, not a reviewed classification. GetSimilarPastFailures
-- was its only reader; that read now uses operator_category, leaving
-- classification_category write-only. The raw override reason is still kept in
-- mapped_from_override_category, so the derived column carries no information
-- that column doesn't already hold. Drop it.
--
-- Data-safe: screentest_classification_corrections is empty fleet-wide
-- (CorrectionCaptureEnabled is off in every environment), so no rows lose data.
ALTER TABLE screentest_classification_corrections
    ADD COLUMN IF NOT EXISTS operator_category TEXT
        CHECK (operator_category IS NULL OR operator_category IN
            ('GPU', 'NETWORK', 'MEMORY', 'HEALTH', 'INFRASTRUCTURE', 'SOFTWARE', 'UNKNOWN'));

ALTER TABLE screentest_classification_corrections
    DROP COLUMN IF EXISTS classification_category;

---- create above / drop below ----

ALTER TABLE screentest_classification_corrections
    ADD COLUMN IF NOT EXISTS classification_category TEXT NOT NULL DEFAULT 'UNKNOWN';
ALTER TABLE screentest_classification_corrections
    ALTER COLUMN classification_category DROP DEFAULT;

ALTER TABLE screentest_classification_corrections
    DROP COLUMN IF EXISTS operator_category;
