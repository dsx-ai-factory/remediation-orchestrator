-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- shadow_agent_reasoning records the agent's evidence sentence on the shadow
-- comparison of regex-matched rows, so a regex/agent disagreement captures why,
-- not just which category differed. Nullable — the agent isn't required to emit
-- a non-empty evidence sentence.

ALTER TABLE screentest_failure_classifications
    ADD COLUMN IF NOT EXISTS shadow_agent_reasoning TEXT;

---- create above / drop below ----

ALTER TABLE screentest_failure_classifications
    DROP COLUMN IF EXISTS shadow_agent_reasoning;
