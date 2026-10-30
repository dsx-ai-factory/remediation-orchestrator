-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- The script and temporal indexers look for runs to analyze on every batch. Only running
-- and newly finished runs match, a few hundred rows, but no index served the filter, so
-- each lookup and pending count read the whole table.
--
-- Each predicate repeats the three branches of the indexer's filter, without the
-- running cooldown cutoff. Postgres proves that an OR filter implies an OR predicate only
-- when every filter branch implies one predicate branch, so merged branches leave the
-- index unused.
--
-- A failed concurrent build leaves an invalid same-name index that IF NOT EXISTS would
-- accept, so each is dropped first to make retries converge.
DROP INDEX CONCURRENTLY IF EXISTS idx_script_workflow_runs_index_candidates;

CREATE INDEX CONCURRENTLY idx_script_workflow_runs_index_candidates
    ON script_workflow_runs (last_analyzed_at ASC NULLS FIRST)
    WHERE skip_indexing = FALSE
      AND (
        last_analyzed_at IS NULL
        OR status = 'RUNNING'
        OR completed_at > last_analyzed_at
      );

-- The script candidate lookup was the only reader of idx_script_workflow_runs_last_analyzed.
-- Re-analysis adds a key at its right edge every minute, and finished runs keep their last
-- key on those pages forever, so vacuum cannot free them and the index grows past the
-- table. The candidate index drops a run after its final analysis, so its old pages empty out.
DROP INDEX CONCURRENTLY IF EXISTS idx_script_workflow_runs_last_analyzed;

DROP INDEX CONCURRENTLY IF EXISTS idx_temporal_runs_index_candidates;

CREATE INDEX CONCURRENTLY idx_temporal_runs_index_candidates
    ON temporal_runs (workflow_type, last_analyzed_at ASC NULLS FIRST)
    WHERE last_analyzed_at IS NULL
      OR status = 'RUNNING'
      OR completed_at > last_analyzed_at;

-- idx_temporal_runs_workflow_type_analyzed grows the same way. Besides the candidate lookup,
-- only the run list's workflow_type filter reads it, and that list already reads every run
-- of the tenant to sort by started_at.
DROP INDEX CONCURRENTLY IF EXISTS idx_temporal_runs_workflow_type_analyzed;

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_script_workflow_runs_last_analyzed;

CREATE INDEX CONCURRENTLY idx_script_workflow_runs_last_analyzed
    ON script_workflow_runs (last_analyzed_at) WHERE last_analyzed_at IS NOT NULL;

DROP INDEX CONCURRENTLY IF EXISTS idx_temporal_runs_workflow_type_analyzed;

CREATE INDEX CONCURRENTLY idx_temporal_runs_workflow_type_analyzed
    ON temporal_runs (workflow_type, last_analyzed_at ASC NULLS FIRST);

DROP INDEX CONCURRENTLY IF EXISTS idx_temporal_runs_index_candidates;

DROP INDEX CONCURRENTLY IF EXISTS idx_script_workflow_runs_index_candidates;
