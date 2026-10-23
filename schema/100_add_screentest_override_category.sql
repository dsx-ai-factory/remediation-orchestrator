-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
