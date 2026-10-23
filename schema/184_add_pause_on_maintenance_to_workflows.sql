-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE workflows ADD COLUMN IF NOT EXISTS pause_on_maintenance BOOLEAN NOT NULL DEFAULT FALSE;

---- create above / drop below ----

ALTER TABLE workflows DROP COLUMN IF EXISTS pause_on_maintenance;
