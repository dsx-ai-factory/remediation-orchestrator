-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE scripts 
ADD COLUMN tags TEXT[] DEFAULT ARRAY[]::TEXT[] NOT NULL;

CREATE INDEX idx_scripts_tags ON scripts USING GIN (tags);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_scripts_tags;
ALTER TABLE scripts DROP COLUMN tags;
