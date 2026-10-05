-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- v2 schema run-level artifacts, linked to screentest_run_summaries.
-- v1 results use per-test artifact_path on screentest_run_results; this table
-- stores the top-level artifacts array from v2 JSON which is per-run, not per-test.
CREATE TABLE IF NOT EXISTS screentest_run_artifacts (
    id         BIGSERIAL    PRIMARY KEY,
    summary_id BIGINT       NOT NULL REFERENCES screentest_run_summaries(id) ON DELETE CASCADE,
    artifact_id TEXT        NOT NULL,
    name       TEXT         NOT NULL,
    location   TEXT         NOT NULL,
    type       TEXT         NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_screentest_run_artifacts_summary_id
    ON screentest_run_artifacts(summary_id);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_run_artifacts_summary_id;
DROP TABLE IF EXISTS screentest_run_artifacts;
