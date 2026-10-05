-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Agent Indexer: self-indexing for agent workflows
-- Designed for both UI rendering and analytics (tool path analysis)

CREATE TABLE IF NOT EXISTS agent_runs (
    id BIGSERIAL PRIMARY KEY,

    -- Temporal identity
    workflow_id TEXT NOT NULL,
    run_id TEXT NOT NULL,
    parent_workflow_id TEXT NULL,
    parent_run_id TEXT NULL,
    agent_label TEXT NOT NULL DEFAULT 'default',

    -- Agent configuration (immutable after start)
    initial_prompt TEXT NOT NULL,
    choices JSONB NOT NULL DEFAULT '{}',
    tools JSONB NOT NULL DEFAULT '[]',
    timeout_seconds INT NULL,
    max_iterations INT NULL,
    require_approval BOOLEAN NULL,

    -- Current state (updated during execution)
    status TEXT NOT NULL, -- RUNNING, COMPLETED, FAILED, TIMED_OUT, ERROR
    current_iteration INT NOT NULL DEFAULT 0,
    waiting_for_approval BOOLEAN NOT NULL DEFAULT FALSE,
    last_error TEXT NULL,

    -- Timing
    started_at TIMESTAMPTZ NOT NULL,
    completed_at TIMESTAMPTZ NULL,
    last_activity_at TIMESTAMPTZ NULL,
    elapsed_seconds INT NULL,

    -- Outcomes (set on completion)
    final_choice TEXT NULL,
    final_description TEXT NULL,
    total_errors INT NULL,

    -- Metadata
    indexed_by_version INT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(workflow_id, run_id)
);

CREATE INDEX IF NOT EXISTS idx_agent_runs_workflow_id ON agent_runs(workflow_id);
CREATE INDEX IF NOT EXISTS idx_agent_runs_status ON agent_runs(status);
CREATE INDEX IF NOT EXISTS idx_agent_runs_started_at ON agent_runs(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_agent_runs_parent ON agent_runs(parent_workflow_id) WHERE parent_workflow_id IS NOT NULL;

-- Individual messages for conversation reconstruction
CREATE TABLE IF NOT EXISTS agent_messages (
    id BIGSERIAL PRIMARY KEY,
    agent_run_id BIGINT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,

    sequence_id INT NOT NULL,
    iteration INT NOT NULL,
    role TEXT NOT NULL,      -- system, user, assistant
    content TEXT NOT NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(agent_run_id, sequence_id)
);

CREATE INDEX IF NOT EXISTS idx_agent_messages_run ON agent_messages(agent_run_id, sequence_id);

-- First-class tool calls for analytics
CREATE TABLE IF NOT EXISTS agent_tool_calls (
    id BIGSERIAL PRIMARY KEY,
    agent_run_id BIGINT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,

    sequence_id INT NOT NULL,
    iteration INT NOT NULL,

    tool_name TEXT NOT NULL,
    tool_input TEXT NULL,      -- The code/expression executed
    tool_output TEXT NULL,     -- Result (truncated if large)
    error TEXT NULL,
    duration_ms INT NULL,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(agent_run_id, sequence_id)
);

CREATE INDEX IF NOT EXISTS idx_agent_tool_calls_run ON agent_tool_calls(agent_run_id, sequence_id);
CREATE INDEX IF NOT EXISTS idx_agent_tool_calls_tool_name ON agent_tool_calls(tool_name);
CREATE INDEX IF NOT EXISTS idx_agent_tool_calls_iteration ON agent_tool_calls(agent_run_id, iteration);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_agent_tool_calls_iteration;
DROP INDEX IF EXISTS idx_agent_tool_calls_tool_name;
DROP INDEX IF EXISTS idx_agent_tool_calls_run;
DROP TABLE IF EXISTS agent_tool_calls;

DROP INDEX IF EXISTS idx_agent_messages_run;
DROP TABLE IF EXISTS agent_messages;

DROP INDEX IF EXISTS idx_agent_runs_parent;
DROP INDEX IF EXISTS idx_agent_runs_started_at;
DROP INDEX IF EXISTS idx_agent_runs_status;
DROP INDEX IF EXISTS idx_agent_runs_workflow_id;
DROP TABLE IF EXISTS agent_runs;
