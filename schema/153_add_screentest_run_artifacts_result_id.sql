-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Per-test linkage for v2 artifacts, stored as a nullable result_id on
-- screentest_run_artifacts. Each artifact row carries the first
-- screentest_run_results.id that referenced it via the test's artifact_ids[]
-- JSON field; subsequent tests that share the same artifact UUID are not
-- linked. NULL means the artifact is run-level only (no per-test reference).
--
-- This is a single-owner shape (1:N from result to artifact, not M:N).
-- If shared artifact UUIDs across tests become common in v2 inputs, this
-- column should be replaced with a screentest_run_result_artifacts join
-- table — see ParsedTest.ArtifactIDs godoc for the producer-side contract.

ALTER TABLE screentest_run_artifacts
    ADD COLUMN result_id BIGINT REFERENCES screentest_run_results(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_screentest_run_artifacts_result_id
    ON screentest_run_artifacts (result_id);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_run_artifacts_result_id;
ALTER TABLE screentest_run_artifacts DROP COLUMN result_id;
