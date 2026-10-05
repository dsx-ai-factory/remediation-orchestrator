-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add updated_by column to track who modified feature flags
ALTER TABLE boolean_feature_flags ADD COLUMN IF NOT EXISTS updated_by TEXT NOT NULL DEFAULT 'unknown';

---- create above / drop below ----

ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS updated_by;

