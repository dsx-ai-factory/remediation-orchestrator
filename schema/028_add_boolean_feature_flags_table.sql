-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE IF NOT EXISTS boolean_feature_flags (
    flag_name TEXT PRIMARY KEY,
    flag_value BOOLEAN NOT NULL,
    updated_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Create a trigger to automatically update the updated_at timestamp
CREATE OR REPLACE FUNCTION update_boolean_feature_flags_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = CURRENT_TIMESTAMP;
    RETURN NEW;
END;
$$ language 'plpgsql';

CREATE TRIGGER update_boolean_feature_flags_updated_at
    BEFORE UPDATE ON boolean_feature_flags
    FOR EACH ROW
    EXECUTE FUNCTION update_boolean_feature_flags_updated_at(); 

---- create above / drop below ----

DROP TRIGGER IF EXISTS update_boolean_feature_flags_updated_at ON boolean_feature_flags;
DROP FUNCTION IF EXISTS update_boolean_feature_flags_updated_at();
DROP TABLE IF EXISTS boolean_feature_flags;