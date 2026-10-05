-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Reap script_workflow_runs rows stuck at status='RUNNING' with non-empty indexing_error 
-- and retries already maxed out, started before 2025-12-17 (when the INDEXING_ERROR
-- transition shipped). Earlier code left these pinned at RUNNING when
-- retries hit the cap, and the indexer's retry filter then permanently
-- shelved them. Idempotent.

UPDATE script_workflow_runs
SET status = 'INDEXING_ERROR',
    updated_at = NOW()
WHERE status = 'RUNNING'
  AND indexing_retries >= 3
  AND started_at < '2025-12-17'
  AND indexing_error IS NOT NULL;

---- create above / drop below ----

-- One-way: prior status values were not snapshotted.
