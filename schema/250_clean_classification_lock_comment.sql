-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Databases that already applied migration 156 do not rerun its updated comment.
COMMENT ON COLUMN screentest_failure_classifications.claimer_run_id IS
    'Temporal workflow RunID that holds the agent_running lock. NULL when state is not agent_running, or when the row predates claimer_run_id tracking. Same-RunID reclaim of agent_running is permitted (worker-crash orphan recovery within the same execution); cross-RunID hijack is refused.';

---- create above / drop below ----

-- Rolling back the version must not restore the removed issue reference.
SELECT 1;
