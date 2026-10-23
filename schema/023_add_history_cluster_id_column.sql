-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- add cluster_id to node_history table and create index
alter table node_history add column cluster_id text not null default '';
create index idx_node_history_cluster_id ON node_history (cluster_id, hostname);

---- create above / drop below ----

-- restore original schema
drop index idx_node_history_cluster_id;
alter table node_history drop column cluster_id;
