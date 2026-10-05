-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add IP field to datacenter_nodes table
ALTER TABLE datacenter_nodes ADD COLUMN ip inet;

-- Create index on IP for efficient lookups
CREATE INDEX idx_datacenter_nodes_ip ON datacenter_nodes(ip);

-- Add unique constraint on cluster_id, ip, version where ip is not null
CREATE UNIQUE INDEX idx_datacenter_nodes_cluster_ip_version_unique 
ON datacenter_nodes (cluster_id, ip, version) 
WHERE ip IS NOT NULL;

---- create above / drop below ----

-- Revert changes
DROP INDEX IF EXISTS idx_datacenter_nodes_cluster_ip_version_unique;
DROP INDEX IF EXISTS idx_datacenter_nodes_ip;
ALTER TABLE datacenter_nodes DROP COLUMN ip; 