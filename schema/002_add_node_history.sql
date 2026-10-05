-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TYPE node_state_type AS ENUM (
  'UNHEALTHY',    -- Recorded when a node fails a healthcheck (tags: reason for failure, e.g., "disk_failure", "network_error"), we record this one with a backdated created_at timestamp if we have one
  'IN_BREAKFIX',  -- Recorded when the breakfix workflow is initiated for a node
  'ATTEMPTING_REPAIR',    -- Recorded when a repair action is initiated for a node (tags: type of repair, e.g., "disk_replacement", "software_update")
  'MANUAL_INTERVENTION_REQUIRED',  -- Recorded when a node requires manual intervention (tags: reason for manual intervention, e.g., " failed_autoremediation", " hardware_failure")
  'RETURNED_TO_CSP',  -- Recorded when a node is handed back to the CSP
  'HEALTHY'      -- Recorded when a node passes a healthcheck and is returned to production
);

create table node_history (
  id uuid primary key default gen_random_uuid(),
  created_at timestamptz not null default now(),

  node_id text not null,
  workflow_id text not null,
  node_state node_state_type not null,
  tags jsonb not null default '{}'
);

create index node_history_node_states on node_history (node_state);

create index node_history_recent_state on node_history (node_id, created_at desc);

create index idx_node_history_created_at on node_history (created_at);

create index idx_node_history_state_created_at on node_history (node_state, created_at);


---- create above / drop below ----

drop table node_history;
