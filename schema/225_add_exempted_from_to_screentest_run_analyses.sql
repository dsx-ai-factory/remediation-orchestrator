-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Record the recommendation a script-side rule overrode, so counting overrides
-- does not mean matching status_reason. That column is rendered to operators as
-- the run's reason, so its wording belongs to them; a query that depends on it
-- breaks the next time someone improves the sentence. Nullable: almost every
-- analysis stores the agent's own verdict and overrides nothing.

ALTER TABLE screentest_run_analyses
    ADD COLUMN exempted_from TEXT;

-- Same domain and the same single writer as recommendation, so it carries the
-- same defense-in-depth against a Starlark script drifting from the CHOICES
-- contract. NULL is the common case: nothing was overridden.
ALTER TABLE screentest_run_analyses
    ADD CONSTRAINT screentest_run_analyses_exempted_from_check
    CHECK (exempted_from IS NULL OR exempted_from IN (
        'RETEST',
        'ESCALATE_HARDWARE',
        'HOLD_FOR_INVESTIGATION'
    ));

---- create above / drop below ----

ALTER TABLE screentest_run_analyses
    DROP CONSTRAINT IF EXISTS screentest_run_analyses_exempted_from_check;

ALTER TABLE screentest_run_analyses
    DROP COLUMN exempted_from;
