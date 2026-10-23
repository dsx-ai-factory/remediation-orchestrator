-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table node_history 
add column breakfix_id bigint not null default 0;

CREATE UNIQUE INDEX idx_node_history_breakfix_id ON node_history (breakfix_id, id);

CREATE UNIQUE INDEX idx_node_history_hostname_breakfix_id ON node_history (hostname, breakfix_id, id);

---- create above / drop below ----

alter table node_history
drop column breakfix_id;
