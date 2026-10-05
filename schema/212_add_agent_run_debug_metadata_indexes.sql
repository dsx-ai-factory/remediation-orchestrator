-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

---- tern: disable-tx ----

-- Both keys are indexed as text, not ::bigint. debug_metadata is arbitrary
-- caller-supplied JSONB, and a cast in the index expression makes any
-- non-integer value under these keys fail the INSERT itself, not just the
-- lookup.
--
-- Failed concurrent builds leave an invalid same-name index that IF NOT EXISTS
-- would accept, so drop before creating.
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_runs_debug_metadata_failure_id;

CREATE INDEX CONCURRENTLY idx_agent_runs_debug_metadata_failure_id
    ON agent_runs (tenant_uuid, (debug_metadata->>'failure_id'))
    WHERE debug_metadata ? 'failure_id';

DROP INDEX CONCURRENTLY IF EXISTS idx_agent_runs_debug_metadata_summary_id;

CREATE INDEX CONCURRENTLY idx_agent_runs_debug_metadata_summary_id
    ON agent_runs (tenant_uuid, (debug_metadata->>'summary_id'))
    WHERE debug_metadata ? 'summary_id';

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_agent_runs_debug_metadata_failure_id;
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_runs_debug_metadata_summary_id;
