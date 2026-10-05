-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Causal Graph: per-run nodes + edges + a learned function→role cache,
-- used by the causalgraph package to model breakfix workflows.

-- One row per graph build snapshot. This prevents a partial graph from a RUNNING
-- workflow being mistaken for a final graph after new events arrive.
CREATE TABLE IF NOT EXISTS causal_graph_runs (
    id BIGSERIAL PRIMARY KEY,
    workflow_run_id BIGINT NOT NULL REFERENCES script_workflow_runs(id) ON DELETE CASCADE,
    graph_type TEXT NOT NULL,
    graph_run_id BIGINT NOT NULL,

    source_status TEXT NOT NULL,
    source_completed_at TIMESTAMPTZ NULL,
    source_complete BOOLEAN NOT NULL DEFAULT FALSE,
    source_max_sequence_id INT NOT NULL DEFAULT 0,

    node_count INT NOT NULL DEFAULT 0,
    edge_count INT NOT NULL DEFAULT 0,

    built_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(workflow_run_id, graph_type, graph_run_id)
);

CREATE INDEX IF NOT EXISTS idx_causal_graph_runs_type_run ON causal_graph_runs(graph_type, graph_run_id);
CREATE INDEX IF NOT EXISTS idx_causal_graph_runs_source_complete ON causal_graph_runs(source_complete);

-- One row per causal graph node. Edges are stored separately in causal_graph_edges.
CREATE TABLE IF NOT EXISTS causal_graph_nodes (
    id BIGSERIAL PRIMARY KEY,
    causal_graph_run_id BIGINT NOT NULL REFERENCES causal_graph_runs(id) ON DELETE CASCADE,

    call_sequence_id INT NOT NULL,
    return_sequence_id INT NULL,

    function_name TEXT NOT NULL,

    -- Role in the causal graph (TRIGGER, DIAGNOSIS, PRECHECK, ACTION, COLLECTION, PARSING, DECISION, FIX, VALIDATION, ESCALATION, POST_ESCALATION, TERMINAL)
    role TEXT NOT NULL,

    -- Inferred outcome from generic return-value contracts (SUCCESS, FAIL, NOT_INFERRED)
    inferred_outcome TEXT NULL,

    -- How this was classified: "llm", "cache", or "deterministic"
    classified_by TEXT NOT NULL DEFAULT 'llm',

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(causal_graph_run_id, call_sequence_id)
);

CREATE INDEX IF NOT EXISTS idx_causal_graph_nodes_run ON causal_graph_nodes(causal_graph_run_id);
CREATE INDEX IF NOT EXISTS idx_causal_graph_nodes_role ON causal_graph_nodes(causal_graph_run_id, role);

-- Directed edges between nodes within one run.
CREATE TABLE IF NOT EXISTS causal_graph_edges (
    id BIGSERIAL PRIMARY KEY,
    causal_graph_run_id BIGINT NOT NULL REFERENCES causal_graph_runs(id) ON DELETE CASCADE,

    from_sequence_id INT NOT NULL,
    to_sequence_id INT NOT NULL,
    edge_type TEXT NOT NULL, -- CAUSED, ATTEMPTED, THEN, VALIDATED_BY, FAILED_THEN, ESCALATED_TO, RESOLVED_VIA

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(causal_graph_run_id, from_sequence_id, to_sequence_id, edge_type)
);

CREATE INDEX IF NOT EXISTS idx_causal_graph_edges_run ON causal_graph_edges(causal_graph_run_id);

CREATE TABLE IF NOT EXISTS causal_graph_run_links (
    parent_causal_graph_run_id BIGINT NOT NULL REFERENCES causal_graph_runs(id) ON DELETE CASCADE,
    child_causal_graph_run_id BIGINT NOT NULL REFERENCES causal_graph_runs(id) ON DELETE CASCADE,
    parent_call_sequence_id INT NOT NULL,
    link_type TEXT NOT NULL DEFAULT 'child_workflow',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY(parent_causal_graph_run_id, child_causal_graph_run_id)
);

CREATE INDEX IF NOT EXISTS idx_causal_graph_run_links_child ON causal_graph_run_links(child_causal_graph_run_id);

-- Learned function context → role mapping; short-circuits the LLM for known runtime paths.
CREATE TABLE IF NOT EXISTS function_role_cache (
    id BIGSERIAL PRIMARY KEY,
    tenant_uuid UUID NOT NULL,
    function_name TEXT NOT NULL,
    subcommand TEXT NOT NULL DEFAULT '',
    call_path TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL,
    hit_count INT NOT NULL DEFAULT 1,
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(tenant_uuid, function_name, subcommand, call_path)
);

CREATE INDEX IF NOT EXISTS idx_function_role_cache_tenant_uuid ON function_role_cache(tenant_uuid);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_function_role_cache_tenant_uuid;
DROP TABLE IF EXISTS function_role_cache;
DROP INDEX IF EXISTS idx_causal_graph_run_links_child;
DROP TABLE IF EXISTS causal_graph_run_links;
DROP INDEX IF EXISTS idx_causal_graph_edges_run;
DROP TABLE IF EXISTS causal_graph_edges;
DROP INDEX IF EXISTS idx_causal_graph_nodes_role;
DROP INDEX IF EXISTS idx_causal_graph_nodes_run;
DROP TABLE IF EXISTS causal_graph_nodes;
DROP INDEX IF EXISTS idx_causal_graph_runs_source_complete;
DROP INDEX IF EXISTS idx_causal_graph_runs_type_run;
DROP TABLE IF EXISTS causal_graph_runs;
