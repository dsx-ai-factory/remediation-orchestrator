-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Fold stored screen-test hostnames to their leading label.
--
-- Producers name a host either qualified or short, while node_history and the
-- group history rows record only the leading label. Reads that crossed those
-- tables had to fold one side in SQL, which also cost them the hostname index.
-- Both writers fold from here on; this brings the rows already stored onto the
-- same convention so every read compares exactly.
--
-- Both tables are folded together because a metric row and a node row come from
-- one parse and are filtered against a single caller-supplied host list, so
-- folding one without the other would match a node's test-level metrics while
-- excluding its per-host ones.
--
-- Either column can hold a directed pair ('a → b') naming two hosts rather than
-- one. Those are skipped: split_part would cut a pair down to its first member
-- and the throughput matrix, which splits on the arrow, would then read it as a
-- per-host row.

UPDATE screentest_run_results_nodes
   SET hostname = split_part(hostname, '.', 1)
 WHERE hostname LIKE '%.%'
   AND hostname NOT LIKE '%→%';

UPDATE screentest_run_result_metrics
   SET hostname = split_part(hostname, '.', 1)
 WHERE hostname LIKE '%.%'
   AND hostname NOT LIKE '%→%';

---- create above / drop below ----

-- Intentionally empty: the domain each name carried is recorded nowhere else,
-- so the fold cannot be reversed. Precedent for a one-way backfill down: 238.
