-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add the budget_exhausted classification state (DCA-7978). The per-summary
-- fan-out settles failures it skips once the per-run token budget is spent into
-- this state, distinct from unclassifiable (a classifier evaluated the failure
-- and declined). The split lets operators isolate budget-skipped failures for
-- later analysis. Pairs with source NULL — no classifier ran.

ALTER TABLE screentest_failure_classifications
    DROP CONSTRAINT IF EXISTS screentest_failure_classifications_state_check;
ALTER TABLE screentest_failure_classifications
    ADD CONSTRAINT screentest_failure_classifications_state_check
    CHECK (state IN (
        'regex_matched',
        'regex_unmatched',
        'agent_running',
        'agent_classified',
        'agent_errored',
        'agent_capped',
        'unclassifiable',
        'budget_exhausted'
    ));

ALTER TABLE screentest_failure_classifications
    DROP CONSTRAINT IF EXISTS screentest_failure_classifications_state_source_couple;
ALTER TABLE screentest_failure_classifications
    ADD CONSTRAINT screentest_failure_classifications_state_source_couple CHECK (
        (state = 'regex_matched'    AND source = 'regex')
        OR (state = 'regex_unmatched'  AND source IS NULL)
        OR (state = 'agent_running'    AND source IS NULL)
        OR (state = 'agent_classified' AND source = 'agent')
        OR (state = 'agent_errored'    AND source = 'agent')
        OR (state = 'agent_capped'     AND source = 'agent')
        OR (state = 'unclassifiable'   AND (source IS NULL OR source = 'agent'))
        OR (state = 'budget_exhausted' AND source IS NULL)
    );

---- create above / drop below ----

ALTER TABLE screentest_failure_classifications
    DROP CONSTRAINT IF EXISTS screentest_failure_classifications_state_source_couple;
ALTER TABLE screentest_failure_classifications
    ADD CONSTRAINT screentest_failure_classifications_state_source_couple CHECK (
        (state = 'regex_matched'    AND source = 'regex')
        OR (state = 'regex_unmatched'  AND source IS NULL)
        OR (state = 'agent_running'    AND source IS NULL)
        OR (state = 'agent_classified' AND source = 'agent')
        OR (state = 'agent_errored'    AND source = 'agent')
        OR (state = 'agent_capped'     AND source = 'agent')
        OR (state = 'unclassifiable'   AND (source IS NULL OR source = 'agent'))
    );

ALTER TABLE screentest_failure_classifications
    DROP CONSTRAINT IF EXISTS screentest_failure_classifications_state_check;
ALTER TABLE screentest_failure_classifications
    ADD CONSTRAINT screentest_failure_classifications_state_check
    CHECK (state IN (
        'regex_matched',
        'regex_unmatched',
        'agent_running',
        'agent_classified',
        'agent_errored',
        'agent_capped',
        'unclassifiable'
    ));
