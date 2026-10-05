-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Make screentest_pipeline_resets idempotent under Temporal activity retry.
--
-- reset_at is pinned to workflow.Now() before the ResetPipelineDomain activity, so a retried
-- activity re-inserts identical cutoff rows for every node. Promoting the existing lookup index
-- to a UNIQUE index on the natural key lets InsertScreentestResets use ON CONFLICT DO NOTHING,
-- matching the retry idempotency of the RESET markers written in the same transaction.
--
-- reset_at is part of the key on purpose: distinct resets over time carry different timestamps
-- and still insert; only a retry of the same reset (same pinned reset_at) collides. The unique
-- index keeps the same leading columns and reset_at DESC ordering as the old lookup index, so it
-- also serves the get_status MAX(reset_at) reads that index backed.

DROP INDEX IF EXISTS screentest_pipeline_resets_lookup_idx;

-- Defensively drop any duplicate cutoff rows on the natural key before the unique index.
-- A retried reset activity under an intermediate schema (before this index existed) could
-- have inserted duplicate rows for the same pinned reset_at, which would make CREATE UNIQUE
-- INDEX fail. Keep the earliest physical row per key. Mirrors the RESET-marker dedupe in
-- migration 186.
DELETE FROM screentest_pipeline_resets AS a
    USING screentest_pipeline_resets AS b
WHERE a.ctid > b.ctid
  AND a.tenant_uuid        = b.tenant_uuid
  AND a.script_name        = b.script_name
  AND a.entrypoint_name    = b.entrypoint_name
  AND a.datacenter_node_id = b.datacenter_node_id
  AND a.reset_at           = b.reset_at;

CREATE UNIQUE INDEX IF NOT EXISTS uq_screentest_pipeline_resets
    ON screentest_pipeline_resets (tenant_uuid, script_name, entrypoint_name, datacenter_node_id, reset_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS uq_screentest_pipeline_resets;

CREATE INDEX IF NOT EXISTS screentest_pipeline_resets_lookup_idx
    ON screentest_pipeline_resets (tenant_uuid, script_name, entrypoint_name, datacenter_node_id, reset_at DESC);
