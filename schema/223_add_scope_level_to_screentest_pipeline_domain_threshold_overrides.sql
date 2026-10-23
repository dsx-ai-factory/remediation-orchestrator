-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
