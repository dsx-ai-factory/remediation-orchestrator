-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Per-table autovacuum tuning for script_workflow_events. At the default
-- autovacuum_vacuum_scale_factor of 0.2, a 100M+ row table needs tens of
-- millions of dead tuples before autovacuum triggers, so retention deletes
-- were reclaimed almost never (observed: 126 GB heap holding 69M rows).
-- 0.01 + 50k threshold arms vacuum at ~1-2M dead tuples on the big tables
-- and changes nothing meaningful on small ones.
-- ALTER TABLE ... SET (autovacuum_*) takes SHARE UPDATE EXCLUSIVE only; safe online.

ALTER TABLE script_workflow_events SET (
    autovacuum_vacuum_scale_factor = 0.01,
    autovacuum_vacuum_threshold = 50000,
    autovacuum_vacuum_insert_scale_factor = 0.01
);

---- create above / drop below ----

ALTER TABLE script_workflow_events RESET (
    autovacuum_vacuum_scale_factor,
    autovacuum_vacuum_threshold,
    autovacuum_vacuum_insert_scale_factor
);
