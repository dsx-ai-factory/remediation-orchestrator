-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE IF NOT EXISTS repl_sessions (
    id              BIGSERIAL PRIMARY KEY,
    workflow_id     TEXT NOT NULL,
    run_id          TEXT NOT NULL,
    user_id         TEXT NOT NULL,
    cluster_id      TEXT NOT NULL DEFAULT '',
    datacenter_id   TEXT NOT NULL DEFAULT '',
    started_at      TIMESTAMPTZ NOT NULL,
    completed_at    TIMESTAMPTZ,
    status          TEXT NOT NULL DEFAULT 'RUNNING',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(workflow_id, run_id)
);

CREATE INDEX IF NOT EXISTS idx_repl_sessions_status ON repl_sessions(status);
CREATE INDEX IF NOT EXISTS idx_repl_sessions_user_id ON repl_sessions(user_id);
