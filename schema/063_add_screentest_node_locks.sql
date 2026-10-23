-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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