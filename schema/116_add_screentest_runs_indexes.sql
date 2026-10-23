-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE INDEX screentest_runs_created_at_idx ON screentest_runs (created_at DESC);
CREATE INDEX screentest_runs_script_entrypoint_idx ON screentest_runs (script_name, entrypoint_name);
CREATE INDEX screentest_runs_status_idx ON screentest_runs (status);

---- create above / drop below ----

DROP INDEX IF EXISTS screentest_runs_created_at_idx;
DROP INDEX IF EXISTS screentest_runs_script_entrypoint_idx;
DROP INDEX IF EXISTS screentest_runs_status_idx;
