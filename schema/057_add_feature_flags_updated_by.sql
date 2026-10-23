-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add updated_by column to track who modified feature flags
ALTER TABLE boolean_feature_flags ADD COLUMN IF NOT EXISTS updated_by TEXT NOT NULL DEFAULT 'unknown';

---- create above / drop below ----

ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS updated_by;

