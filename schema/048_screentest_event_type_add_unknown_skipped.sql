-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add UNKNOWN and SKIPPED to screentest_event_type enum
-- Note: Adding enum values is irreversible in PostgreSQL; drop section is a no-op.

ALTER TYPE screentest_event_type ADD VALUE IF NOT EXISTS 'UNKNOWN';
ALTER TYPE screentest_event_type ADD VALUE IF NOT EXISTS 'SKIPPED';

---- create above / drop below ----

-- No-op on drop; enum values cannot be removed in PostgreSQL



