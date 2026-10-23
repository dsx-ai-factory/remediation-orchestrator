-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add an index for the screentest topology table.
--
-- The topology table reads the latest screentest history state for many
-- hostnames on each page load. This index supports the latest-by-hostname
-- lookup used by GetLatestHistoryEvents.

CREATE INDEX IF NOT EXISTS idx_screentest_history_hostname_occurred_at ON screentest_history(hostname, occurred_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_history_hostname_occurred_at;
