-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add sync status tracking to datacenter_nodes table

-- Create the sync status enum type
CREATE TYPE sync_status_enum AS ENUM (
    'current',
    'stale',
    'unknown'
);

-- Add sync status columns to datacenter_nodes
ALTER TABLE datacenter_nodes 
ADD COLUMN sync_status sync_status_enum DEFAULT 'unknown';

ALTER TABLE datacenter_nodes 
ADD COLUMN last_synced_at TIMESTAMPTZ;

ALTER TABLE datacenter_nodes 
ADD COLUMN synced_by TEXT;

-- Create index for common queries on sync status
CREATE INDEX idx_datacenter_nodes_sync_status ON datacenter_nodes(sync_status);
CREATE INDEX idx_datacenter_nodes_last_synced_at ON datacenter_nodes(last_synced_at DESC);
CREATE INDEX idx_datacenter_nodes_cluster_sync_status ON datacenter_nodes(cluster_id, sync_status);

---- create above / drop below ----

-- Drop indexes
DROP INDEX IF EXISTS idx_datacenter_nodes_cluster_sync_status;
DROP INDEX IF EXISTS idx_datacenter_nodes_last_synced_at;
DROP INDEX IF EXISTS idx_datacenter_nodes_sync_status;

-- Drop columns
ALTER TABLE datacenter_nodes DROP COLUMN IF EXISTS synced_by;
ALTER TABLE datacenter_nodes DROP COLUMN IF EXISTS last_synced_at;
ALTER TABLE datacenter_nodes DROP COLUMN IF EXISTS sync_status;

-- Drop enum type
DROP TYPE IF EXISTS sync_status_enum; 