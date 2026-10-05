-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Record the node's rack alongside its domain. Rack-scoped pipeline features
-- arrive later, but the naming pattern already resolves racks today, so rows
-- carry rack_name from now on and the rack wave inherits labeled history
-- instead of a backfill. Nullable: flat topologies report the rack name as
-- the domain name, and nodes outside the naming pattern have neither.

ALTER TABLE screentest_pipeline_node_transitions
    ADD COLUMN rack_name TEXT;

ALTER TABLE screentest_pipeline_node_state
    ADD COLUMN rack_name TEXT;

---- create above / drop below ----

ALTER TABLE screentest_pipeline_node_state
    DROP COLUMN rack_name;

ALTER TABLE screentest_pipeline_node_transitions
    DROP COLUMN rack_name;
