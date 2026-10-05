-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE screentest_node_locks (
    cluster_id text not null,
    hostname text not null,
    created_at timestamptz not null default now(),
    PRIMARY KEY (cluster_id, hostname)
);

CREATE INDEX screentest_node_locks_created_at ON screentest_node_locks(created_at);

---- create above / drop below ----

DROP INDEX screentest_node_locks_created_at;
DROP TABLE screentest_node_locks;