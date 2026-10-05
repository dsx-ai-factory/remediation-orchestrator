-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- PRISM (DCA-8571 + DCA-8652): per-invocation agent metadata.
-- model_name may differ from the config default if the capability ladder
-- swapped mid-classification. agent_label mirrors the label= kwarg on
-- agent.execute() so per-summary rollups can distinguish agent profiles.
--
-- Columns are nullable so non-agent rows (regex-classifier rows; run-level
-- rollup rows under step='agent_recommendation') leave them NULL. The
-- per-failure path is dormant in production today, so the ALTER is
-- metadata-only (no rewrite).

ALTER TABLE screentest_classification_metrics
    ADD COLUMN IF NOT EXISTS model_name   TEXT,
    ADD COLUMN IF NOT EXISTS effort_level TEXT,
    ADD COLUMN IF NOT EXISTS agent_label  TEXT;

---- create above / drop below ----

ALTER TABLE screentest_classification_metrics
    DROP COLUMN IF EXISTS model_name,
    DROP COLUMN IF EXISTS effort_level,
    DROP COLUMN IF EXISTS agent_label;
