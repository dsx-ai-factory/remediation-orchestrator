-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Create a sequence for generating unique breakfix IDs
-- This fixes the race condition where concurrent workflows could generate the same breakfix_id
CREATE SEQUENCE IF NOT EXISTS breakfix_id_seq START WITH 1;

-- Set the sequence to start from the current max breakfix_id + 1
-- This ensures we don't reuse existing IDs
SELECT setval('breakfix_id_seq', COALESCE((SELECT MAX(breakfix_id) FROM node_history), 0) + 1, false);

---- create above / drop below ----

-- Drop the sequence
DROP SEQUENCE IF EXISTS breakfix_id_seq;

