-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE IF NOT EXISTS analysis_llm_summary_cache (
    workflow_run_id BIGINT NOT NULL REFERENCES script_workflow_runs(id) ON DELETE CASCADE,
    summary_kind TEXT NOT NULL,
    -- Script workflow run id for workflow summaries, agent run id for agent summaries.
    subject_run_id BIGINT NOT NULL,
    version TEXT NOT NULL,
    result JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (workflow_run_id, summary_kind, subject_run_id, version)
);

---- create above / drop below ----

DROP TABLE IF EXISTS analysis_llm_summary_cache;
