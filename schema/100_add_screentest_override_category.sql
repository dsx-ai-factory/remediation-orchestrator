-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'screentest_override_category') THEN
        CREATE TYPE screentest_override_category AS ENUM (
            'transient_failure',
            'infrastructure_error',
            'test_config_error',
            'environment_error',
            'threshold_error',
            'other'
        );
    END IF;
END
$$;

ALTER TABLE screentest_overrides
    ADD COLUMN IF NOT EXISTS override_category screentest_override_category NOT NULL DEFAULT 'other';

CREATE INDEX IF NOT EXISTS idx_screentest_overrides_category ON screentest_overrides(override_category);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_overrides_category;
ALTER TABLE screentest_overrides DROP COLUMN IF EXISTS override_category;
DROP TYPE IF EXISTS screentest_override_category;
