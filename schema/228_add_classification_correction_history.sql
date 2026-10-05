-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Append-only log of operator classification corrections. Rows never update,
-- so there is no created_at/updated_at. BIGSERIAL id gives the
-- (corrected_at, id) ordering a monotone tiebreaker.
CREATE TABLE screentest_classification_correction_history (
    id                BIGSERIAL,
    tenant_uuid       UUID        NOT NULL,   -- no DEFAULT: an omitted tenant must fail loud
    failure_id        BIGINT      NOT NULL,
    operator_category TEXT        NOT NULL
        -- Keep in sync with the projection's CHECK (migration 194).
        CONSTRAINT screentest_correction_history_operator_category_check
        CHECK (operator_category IN ('GPU','NETWORK','MEMORY','HEALTH','INFRASTRUCTURE','SOFTWARE','UNKNOWN')),
    -- Caller-supplied failure_category from a read before this write; may lag
    -- the classifier, and is NULL if no verdict existed at that read.
    original_category TEXT,
    -- Override disposition this event rode with; NULL on the direct path.
    mapped_from_override_category TEXT,
    source            TEXT        NOT NULL
        CONSTRAINT screentest_correction_history_source_check
        CHECK (source IN ('direct','override')),
    -- NULL means the author is unknown (the caller had no user identity).
    -- Agreement analysis counts DISTINCT corrected_by, which skips NULLs.
    corrected_by      TEXT,
    corrected_at      TIMESTAMPTZ NOT NULL,
    CONSTRAINT screentest_correction_history_pkey
        PRIMARY KEY (tenant_uuid, id),
    CONSTRAINT screentest_correction_history_failure_id_fkey
        FOREIGN KEY (tenant_uuid, failure_id)
        REFERENCES screentest_test_failures (tenant_uuid, id) ON DELETE CASCADE
);

COMMENT ON TABLE screentest_classification_correction_history IS 'Append-only event log of operator classification corrections. Written only by FailureClassificationStore.UpsertCorrections, atomically with the screentest_classification_corrections projection - do not write either table directly. ON DELETE CASCADE binds rows to the parent failure.';

CREATE INDEX idx_screentest_correction_history_failure_timeline
    ON screentest_classification_correction_history (tenant_uuid, failure_id, corrected_at, id);

-- The projection gets the same unknown-author semantics. Metadata-only; the
-- rollout checklist verifies the table is empty per cluster before deploy.
ALTER TABLE screentest_classification_corrections
    ALTER COLUMN corrected_by DROP NOT NULL;

---- create above / drop below ----

-- Backfill before re-tightening: pre-228 code attributed unknown authors as
-- 'unknown-user', so a downgrade restores that value rather than failing.
UPDATE screentest_classification_corrections
    SET corrected_by = 'unknown-user'
    WHERE corrected_by IS NULL;
ALTER TABLE screentest_classification_corrections
    ALTER COLUMN corrected_by SET NOT NULL;

DROP TABLE IF EXISTS screentest_classification_correction_history;
