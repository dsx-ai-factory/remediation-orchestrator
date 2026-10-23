-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

alter table node_history 
add column run_id text not null default '';

---- create above / drop below ----

alter table node_history 
drop column run_id;
