-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add debug_metadata JSONB column to agent_runs for storing arbitrary
-- key-value data alongside each agent run (e.g. diagnostic recommendation context).

ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS debug_metadata JSONB NULL;

---- create above / drop below ----

ALTER TABLE agent_runs DROP COLUMN IF EXISTS debug_metadata;
