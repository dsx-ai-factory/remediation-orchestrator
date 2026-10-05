-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add soft delete columns to feature flags table
ALTER TABLE boolean_feature_flags ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMP WITH TIME ZONE;
ALTER TABLE boolean_feature_flags ADD COLUMN IF NOT EXISTS deleted_by TEXT;

-- Create an index to efficiently query non-deleted flags
CREATE INDEX IF NOT EXISTS idx_boolean_feature_flags_deleted_at ON boolean_feature_flags (deleted_at) WHERE deleted_at IS NULL;

-- Drop the existing unique constraint on flag_name (from migration 061)
ALTER TABLE boolean_feature_flags DROP CONSTRAINT IF EXISTS boolean_feature_flags_flag_name_unique;

-- Create a partial unique constraint on flag_name where deleted_at is null
-- This replaces the previous full unique constraint and allows multiple deleted records with the same name, but only one active record
CREATE UNIQUE INDEX IF NOT EXISTS boolean_feature_flags_flag_name_unique ON boolean_feature_flags (flag_name) WHERE deleted_at IS NULL;

-- Add constraint: deleted_at can only be set when flag_value is false
ALTER TABLE boolean_feature_flags ADD CONSTRAINT boolean_feature_flags_deleted_only_when_disabled 
  CHECK (deleted_at IS NULL OR flag_value = false);

---- create above / drop below ----

-- Drop the check constraint
ALTER TABLE boolean_feature_flags DROP CONSTRAINT IF EXISTS boolean_feature_flags_deleted_only_when_disabled;

-- Drop the partial unique constraint
DROP INDEX IF EXISTS boolean_feature_flags_flag_name_unique;

-- Restore the original full unique constraint on flag_name
ALTER TABLE boolean_feature_flags ADD CONSTRAINT boolean_feature_flags_flag_name_unique UNIQUE (flag_name);

-- Drop the soft delete index and columns
DROP INDEX IF EXISTS idx_boolean_feature_flags_deleted_at;
ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS deleted_by;
ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS deleted_at;

