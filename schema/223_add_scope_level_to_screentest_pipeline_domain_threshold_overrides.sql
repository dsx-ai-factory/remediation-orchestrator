-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- scope_level records the grouping unit a threshold override was filed at, derived from
-- the phase's registered grouping unit at write time (see pipeline/phases.go). Domain is
-- today's only grouping unit, so the column default is also the correct backfill for
-- every pre-migration row: it derives from the phase's current grouping unit where
-- derivable, else domain.

ALTER TABLE screentest_pipeline_domain_threshold_overrides
    ADD COLUMN scope_level TEXT NOT NULL DEFAULT 'domain';
ALTER TABLE screentest_pipeline_domain_threshold_overrides
    ADD CONSTRAINT chk_screentest_pipeline_domain_threshold_overrides_scope_level_not_empty
    CHECK (scope_level <> '');

---- create above / drop below ----

ALTER TABLE screentest_pipeline_domain_threshold_overrides
    DROP CONSTRAINT chk_screentest_pipeline_domain_threshold_overrides_scope_level_not_empty;
ALTER TABLE screentest_pipeline_domain_threshold_overrides
    DROP COLUMN scope_level;
