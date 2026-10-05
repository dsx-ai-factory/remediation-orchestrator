-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Slurm now always syncs via direct SSH.
-- Remove the obsolete feature flag entry.
DELETE FROM boolean_feature_flags
WHERE flag_name = 'use_direct_ssh_sync';

---- create above / drop below ----

-- Restore the removed flag in disabled state.
INSERT INTO boolean_feature_flags (flag_name, flag_value, updated_by)
SELECT 'use_direct_ssh_sync', false, 'system'
WHERE NOT EXISTS (
    SELECT 1
    FROM boolean_feature_flags
    WHERE flag_name = 'use_direct_ssh_sync'
      AND deleted_at IS NULL
);
