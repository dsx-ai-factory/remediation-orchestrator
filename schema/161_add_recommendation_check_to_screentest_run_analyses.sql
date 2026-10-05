-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Constrain screentest_run_analyses.recommendation to the canonical run-level
-- recommendation set. The run-level analysis workflow is the only writer of
-- this column; the CHECK is defense-in-depth against a Starlark script that
-- drifts from the agent CHOICES contract. NULL stays valid: a run can be
-- analyzed (status completed) without a recommendation when run-recommendation
-- is disabled or the run had no failures to act on.

ALTER TABLE screentest_run_analyses
    ADD CONSTRAINT screentest_run_analyses_recommendation_check
    CHECK (recommendation IS NULL OR recommendation IN (
        'RETEST',
        'ESCALATE_HARDWARE',
        'HOLD_FOR_INVESTIGATION'
    ));

---- create above / drop below ----

ALTER TABLE screentest_run_analyses
    DROP CONSTRAINT IF EXISTS screentest_run_analyses_recommendation_check;
