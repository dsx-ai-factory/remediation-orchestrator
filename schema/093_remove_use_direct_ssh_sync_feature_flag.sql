-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
