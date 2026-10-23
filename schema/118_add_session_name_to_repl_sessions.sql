-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add optional session name to the repl_sessions table

ALTER TABLE repl_sessions ADD COLUMN IF NOT EXISTS session_name TEXT;

---- create above / drop below ----

ALTER TABLE repl_sessions DROP COLUMN IF EXISTS session_name;
