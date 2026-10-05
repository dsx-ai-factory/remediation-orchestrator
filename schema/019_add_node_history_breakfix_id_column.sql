-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

alter table node_history 
add column breakfix_id bigint not null default 0;

CREATE UNIQUE INDEX idx_node_history_breakfix_id ON node_history (breakfix_id, id);

CREATE UNIQUE INDEX idx_node_history_hostname_breakfix_id ON node_history (hostname, breakfix_id, id);

---- create above / drop below ----

alter table node_history
drop column breakfix_id;
