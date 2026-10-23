-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE screentest_history ADD COLUMN phase_name TEXT;

CREATE INDEX idx_screentest_history_phase_name ON screentest_history(phase_name, hostname, occurred_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_history_phase_name;

ALTER TABLE screentest_history DROP COLUMN phase_name;
