-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

DROP TABLE IF EXISTS node_history;
DROP TYPE IF EXISTS node_state_type;

CREATE TYPE node_history_event_type AS ENUM (
	'ENTERED_BREAKFIX',
	'DIAGNOSED',
	'ASSIGNED_TO_ENGINEER',
	'ASSIGNED_TO_PROVIDER',
	'ASSIGNED_TO_OPERATOR',
	'AUTOMATED_REMEDIATION',
	'VALIDATION',
	'EXITED_BREAKFIX',
	'SEEN'
	-- UNSEEN added in 017
	-- GPURTM_FAILURE_PREDICTED added in 022
	-- SCREENTEST added in 033
	-- QUARANTINE added in 074
	-- REPAIR added in 099
);

CREATE TABLE node_history (
  id bigserial,
  created_at timestamptz not null default now(),    -- The time when the event was recorded
  occurred_at timestamptz not null default now(),   -- An event can occur before it was recorded

  node_id text not null,							-- Renamed to hostname in 016
  workflow_id text not null,
  event_type node_history_event_type not null,
  tags jsonb not null default '{}',
  -- breakfix_id added in 019

  PRIMARY KEY (created_at, id)
);

CREATE UNIQUE INDEX idx_node_history_event_type ON node_history (event_type, node_id, created_at, id);

CREATE UNIQUE INDEX idx_node_history_node_id ON node_history (node_id, created_at, id);

CREATE UNIQUE INDEX idx_node_history_id ON node_history (id);

CREATE UNIQUE INDEX idx_node_history_occurred_at ON node_history (occurred_at, id);

---- create above / drop below ----

DROP TABLE node_history;
