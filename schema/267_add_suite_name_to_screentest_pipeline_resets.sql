-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Scope a test reset to one suite. Each suite with dispatch invocations runs as its own
-- orchestration phase named after the suite, and several suites can share one validator, so the
-- (test_script_name, test_workflow_name) pair alone would reset every suite that runs it.
-- NULL keeps the existing meaning: the reset applies to the test in every suite.
--
-- The column is suite_name rather than phase_name because resets already take a pipeline phase
-- (SNST, MRST, ...), and a reset of a whole pipeline phase is expected to get its own column.
--
-- suite_name joins the unique key so a retried reset with the same pinned reset_at still
-- collides under NULLS NOT DISTINCT, as migrations 187 and 221 established.

ALTER TABLE screentest_pipeline_resets
    ADD COLUMN IF NOT EXISTS suite_name TEXT;

COMMENT ON COLUMN screentest_history.phase_name IS
    'Name of the orchestration phase that recorded the event. A suite with dispatch invocations runs as its own phase named after the suite. This is not the pipeline phase type (SNST, MRST, ...).';

COMMENT ON COLUMN screentest_pipeline_resets.suite_name IS
    'Suite this test cutoff applies to, matched against screentest_history.phase_name. NULL applies the cutoff in every suite.';

DROP INDEX IF EXISTS uq_screentest_pipeline_resets;

CREATE UNIQUE INDEX IF NOT EXISTS uq_screentest_pipeline_resets
    ON screentest_pipeline_resets (
        tenant_uuid, script_name, entrypoint_name, datacenter_node_id, reset_at DESC,
        test_script_name, test_workflow_name, suite_name
    )
    NULLS NOT DISTINCT;

---- create above / drop below ----

COMMENT ON COLUMN screentest_history.phase_name IS NULL;

DROP INDEX IF EXISTS uq_screentest_pipeline_resets;

-- Rows that differ only by suite_name would collide under the narrower key. Keep one per key;
-- once the column is gone it reads as a reset of the test in every suite, which re-runs more
-- rather than less.
DELETE FROM screentest_pipeline_resets AS a
    USING screentest_pipeline_resets AS b
WHERE a.ctid > b.ctid
  AND a.tenant_uuid        = b.tenant_uuid
  AND a.script_name        = b.script_name
  AND a.entrypoint_name    = b.entrypoint_name
  AND a.datacenter_node_id = b.datacenter_node_id
  AND a.reset_at           = b.reset_at
  AND a.test_script_name   IS NOT DISTINCT FROM b.test_script_name
  AND a.test_workflow_name IS NOT DISTINCT FROM b.test_workflow_name;

CREATE UNIQUE INDEX IF NOT EXISTS uq_screentest_pipeline_resets
    ON screentest_pipeline_resets (
        tenant_uuid, script_name, entrypoint_name, datacenter_node_id, reset_at DESC,
        test_script_name, test_workflow_name
    )
    NULLS NOT DISTINCT;

ALTER TABLE screentest_pipeline_resets
    DROP COLUMN IF EXISTS suite_name;
