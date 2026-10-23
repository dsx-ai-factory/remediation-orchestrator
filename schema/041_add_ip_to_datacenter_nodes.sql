-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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