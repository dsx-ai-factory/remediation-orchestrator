-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE IF NOT EXISTS screentest_pipeline_domain_threshold_overrides (
    id                 BIGSERIAL   NOT NULL,
    tenant_uuid        UUID        NOT NULL,
    script_name        TEXT        NOT NULL,
    entrypoint_name    TEXT        NOT NULL,
    domain_name        TEXT        NOT NULL,
    phase              screentest_pipeline_phase_type NOT NULL,
    min_nodes          INTEGER     NOT NULL,
    override_reason    TEXT        NOT NULL DEFAULT '',
    created_by         TEXT        NOT NULL CHECK (created_by <> ''),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    used_at            TIMESTAMPTZ,
    invalidated_at     TIMESTAMPTZ,
    -- Free-form audit reason for why an active approval stopped being usable.
    -- Examples: "domain reset", "superseded by newer override",
    -- "approved node count no longer matches current viable cohort".
    invalidated_reason TEXT        NOT NULL DEFAULT '',
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_uuid, id),
    CONSTRAINT chk_screentest_pipeline_domain_threshold_overrides_domain
        CHECK (domain_name <> ''),
    CONSTRAINT chk_screentest_pipeline_domain_threshold_overrides_min_nodes
        CHECK (min_nodes > 0),
    -- An override may be active, consumed, or invalidated, but it must not
    -- have two terminal states. This keeps audit history unambiguous.
    CONSTRAINT chk_screentest_pipeline_domain_threshold_overrides_single_terminal
        CHECK (used_at IS NULL OR invalidated_at IS NULL)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_screentest_pipeline_domain_threshold_overrides_active
    ON screentest_pipeline_domain_threshold_overrides (
        tenant_uuid,
        script_name,
        entrypoint_name,
        domain_name,
        phase
    )
    WHERE used_at IS NULL AND invalidated_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_screentest_pipeline_domain_threshold_overrides_id_lookup
    ON screentest_pipeline_domain_threshold_overrides (
        tenant_uuid,
        script_name,
        entrypoint_name,
        id
    );

CREATE OR REPLACE TRIGGER trg_screentest_pipeline_domain_threshold_overrides_updated_at
    BEFORE UPDATE ON screentest_pipeline_domain_threshold_overrides
    FOR EACH ROW
    EXECUTE FUNCTION screentest_set_updated_at();

---- create above / drop below ----

DROP TRIGGER IF EXISTS trg_screentest_pipeline_domain_threshold_overrides_updated_at
    ON screentest_pipeline_domain_threshold_overrides;
DROP INDEX IF EXISTS idx_screentest_pipeline_domain_threshold_overrides_id_lookup;
DROP INDEX IF EXISTS uq_screentest_pipeline_domain_threshold_overrides_active;
DROP TABLE IF EXISTS screentest_pipeline_domain_threshold_overrides;
