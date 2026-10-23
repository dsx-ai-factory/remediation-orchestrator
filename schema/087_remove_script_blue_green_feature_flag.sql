-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Blue-green script deployment is always enabled.
-- Remove the legacy global flag entry.
DELETE FROM boolean_feature_flags
WHERE flag_name = 'enable_script_blue_green_deployment';

---- create above / drop below ----

-- Restore the legacy flag in disabled state.
INSERT INTO boolean_feature_flags (flag_name, flag_value, updated_by)
SELECT 'enable_script_blue_green_deployment', false, 'system'
WHERE NOT EXISTS (
    SELECT 1
    FROM boolean_feature_flags
    WHERE flag_name = 'enable_script_blue_green_deployment'
      AND deleted_at IS NULL
);
