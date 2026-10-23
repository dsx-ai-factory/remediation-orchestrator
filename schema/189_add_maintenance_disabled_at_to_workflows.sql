-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE workflows ADD COLUMN IF NOT EXISTS maintenance_disabled_at TIMESTAMPTZ;

---- create above / drop below ----

ALTER TABLE workflows DROP COLUMN IF EXISTS maintenance_disabled_at;
