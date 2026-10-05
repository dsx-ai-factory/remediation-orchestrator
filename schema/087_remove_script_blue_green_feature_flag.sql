-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
