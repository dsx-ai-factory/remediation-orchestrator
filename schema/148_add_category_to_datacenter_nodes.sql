-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE datacenter_nodes ADD COLUMN categories text[] NOT NULL DEFAULT '{}';

CREATE INDEX idx_datacenter_nodes_categories ON datacenter_nodes USING GIN(categories);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_datacenter_nodes_categories;
ALTER TABLE datacenter_nodes DROP COLUMN categories;
