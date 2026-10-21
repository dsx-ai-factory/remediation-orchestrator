-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Agent failure classification orphan recovery.
--
-- A Temporal worker crash between activity ACK and workflow durable commit
-- can leave a row stranded in agent_running while the same execution
-- retries. claimer_run_id stamps the lock so the retry can re-acquire it.
-- recovered_at marks the reclaim event because the updated_at trigger
-- (migration 126) doesn't fire on no-op state transitions — without this
-- column, operators can't distinguish recovered rows from rows where the
-- original lock simply persisted.
--
-- Legacy rows with NULL claimer_run_id require manual recovery (out of
-- scope here).
ALTER TABLE screentest_failure_classifications
    ADD COLUMN IF NOT EXISTS claimer_run_id TEXT,
    ADD COLUMN IF NOT EXISTS recovered_at TIMESTAMPTZ;

COMMENT ON COLUMN screentest_failure_classifications.claimer_run_id IS
    'Temporal workflow RunID that holds the agent_running lock. NULL when state is not agent_running, or when the row predates claimer_run_id tracking. Same-RunID reclaim of agent_running is permitted (worker-crash orphan recovery within the same execution); cross-RunID hijack is refused.';

COMMENT ON COLUMN screentest_failure_classifications.recovered_at IS
    'Timestamp of the most recent same-RunID reclaim by AcquireAgentLock. NULL when no reclaim has occurred. The updated_at trigger does not fire on no-op state transitions, so this column is the operator-visible signal for orphan-recovery diagnosis.';

---- create above / drop below ----

ALTER TABLE screentest_failure_classifications
    DROP COLUMN IF EXISTS recovered_at,
    DROP COLUMN IF EXISTS claimer_run_id;
