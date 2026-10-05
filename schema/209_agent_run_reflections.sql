-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Post-run reflections for an agent run: structured artifacts the agent produces
-- after it decides. Two kinds today (capability gaps and the human hand-off);
-- more kinds can be added as rows without a schema change. One row per
-- (run, kind); rows cascade when the parent run is deleted.

CREATE TABLE IF NOT EXISTS agent_run_reflections (
    id BIGSERIAL PRIMARY KEY,
    agent_run_id BIGINT NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    kind TEXT NOT NULL,
    payload JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (agent_run_id, kind)
);

CREATE INDEX IF NOT EXISTS idx_agent_run_reflections_run ON agent_run_reflections(agent_run_id, kind);
CREATE INDEX IF NOT EXISTS idx_agent_run_reflections_kind ON agent_run_reflections(kind);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_agent_run_reflections_kind;
DROP INDEX IF EXISTS idx_agent_run_reflections_run;
DROP TABLE IF EXISTS agent_run_reflections;
