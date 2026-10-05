-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Migrate feature flags table to use UUID as primary key

ALTER TABLE boolean_feature_flags 
ADD COLUMN IF NOT EXISTS id UUID DEFAULT gen_random_uuid() NOT NULL;
ALTER TABLE boolean_feature_flags DROP CONSTRAINT boolean_feature_flags_pkey;
ALTER TABLE boolean_feature_flags ADD PRIMARY KEY (id);
ALTER TABLE boolean_feature_flags ADD CONSTRAINT boolean_feature_flags_flag_name_unique UNIQUE (flag_name);

---- create above / drop below ----

-- Rollback: restore flag_name as primary key
ALTER TABLE boolean_feature_flags DROP CONSTRAINT IF EXISTS boolean_feature_flags_flag_name_unique;
ALTER TABLE boolean_feature_flags DROP CONSTRAINT IF EXISTS boolean_feature_flags_pkey;
ALTER TABLE boolean_feature_flags ADD PRIMARY KEY (flag_name);
-- ALTER TABLE boolean_feature_flags DROP COLUMN IF EXISTS id; -- keep it for data preservation

