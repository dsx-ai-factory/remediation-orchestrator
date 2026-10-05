-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Give screentest_pipeline_node_transitions a first-class author column. Until now the only
-- human-driven transition (RESET, migration 185) smuggled its actor into the free-text reason
-- column; this promotes attribution to its own typed field so it can be read directly off a
-- transition instead of joining screentest_pipeline_resets on a timestamp.
--
-- Nullable by design: automated pipeline transitions (PHASE_*, ROUTED_*, MOVED_*) have no human
-- author and leave this NULL. A non-NULL created_by means a manual command recorded it. The
-- touchless pipeline is not enabled in any environment, so no backfill is needed.
ALTER TABLE screentest_pipeline_node_transitions
    ADD COLUMN created_by TEXT;

---- create above / drop below ----

ALTER TABLE screentest_pipeline_node_transitions
    DROP COLUMN created_by;
