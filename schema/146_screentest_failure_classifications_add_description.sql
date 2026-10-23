-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Failure classification: description column on screentest_failure_classifications.
-- Persists the agent's evidence-sentence (per classify_failure PROMPT
-- "Describe the evidence in one sentence."). Nullable; only the agent
-- classifier path writes it. Operator UI, run-level dashboards, and
-- future MR 7 / MR 8 analytics can surface per-failure evidence for
-- triage support and recommendation reasoning.
--
-- ALTER TABLE ... ADD COLUMN (nullable, no default) on an empty/dormant
-- production table (classification aux is still gated off in prod) is metadata-only
-- in PostgreSQL — no rewrite. Safe under SHARE UPDATE EXCLUSIVE.

ALTER TABLE screentest_failure_classifications
    ADD COLUMN IF NOT EXISTS description TEXT;

---- create above / drop below ----

ALTER TABLE screentest_failure_classifications
    DROP COLUMN IF EXISTS description;
