-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Dynamic thresholds for screentest metrics, keyed by test + metric, optionally
-- specialized by hw/sw config. NULL hw/sw means global (applies to all configs).

CREATE TABLE IF NOT EXISTS screentest_dynamic_thresholds (
    id              BIGSERIAL PRIMARY KEY,

    test_name       TEXT NOT NULL CHECK (test_name <> ''),
    metric_name     TEXT NOT NULL CHECK (metric_name <> ''),
    hardware_config TEXT,
    software_config TEXT,

    threshold_min   DOUBLE PRECISION,
    threshold_max   DOUBLE PRECISION,
    unit            CITEXT,

    sample_count    INT,
    sample_mean     DOUBLE PRECISION,
    sample_stddev   DOUBLE PRECISION,

    active          BOOLEAN NOT NULL DEFAULT TRUE,
    generated_at    TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ,
    created_by      TEXT NOT NULL,
    notes           TEXT,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- NULLS NOT DISTINCT treats NULL as equal so a single (test, metric, NULL, NULL)
-- global row coexists with per-config rows but cannot be duplicated.
CREATE UNIQUE INDEX IF NOT EXISTS idx_threshold_active_lookup
    ON screentest_dynamic_thresholds(test_name, metric_name, hardware_config, software_config)
    NULLS NOT DISTINCT
    WHERE active = TRUE;

CREATE INDEX IF NOT EXISTS idx_threshold_hardware
    ON screentest_dynamic_thresholds(hardware_config)
    WHERE active = TRUE AND hardware_config IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_threshold_test_name
    ON screentest_dynamic_thresholds(test_name)
    WHERE active = TRUE;

CREATE INDEX IF NOT EXISTS idx_threshold_expires
    ON screentest_dynamic_thresholds(expires_at)
    WHERE active = TRUE AND expires_at IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_threshold_generated_at
    ON screentest_dynamic_thresholds(generated_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_threshold_generated_at;
DROP INDEX IF EXISTS idx_threshold_expires;
DROP INDEX IF EXISTS idx_threshold_test_name;
DROP INDEX IF EXISTS idx_threshold_hardware;
DROP INDEX IF EXISTS idx_threshold_active_lookup;
DROP TABLE IF EXISTS screentest_dynamic_thresholds;
