-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE auth_sessions (
    session_id TEXT PRIMARY KEY,
    raw_token  TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_auth_sessions_expires_at ON auth_sessions (expires_at);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_auth_sessions_expires_at;
DROP TABLE IF EXISTS auth_sessions;
