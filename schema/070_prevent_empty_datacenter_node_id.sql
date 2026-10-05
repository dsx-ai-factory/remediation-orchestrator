-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Prevent empty strings in datacenter_node_id column
-- This addresses the issue where nodes with empty datacenter_node_id cause
-- version inflation because all empty IDs are treated as the same node.
-- See: the migration rationale

-- Step 1: Fix existing rows with empty datacenter_node_id
-- This gives each row a unique identifier to stop version inflation
-- Using empty-node-id- prefix so it's clear these are migration-set values
-- These rows will become stale on next sync (expected behavior)
UPDATE datacenter_nodes 
SET datacenter_node_id = 'empty-node-id-' || hostname 
WHERE datacenter_node_id = '';

-- For datacenter_node_identifiers, use system_node_id as placeholder
-- This preserves the data while giving it a unique identifier
UPDATE datacenter_node_identifiers 
SET datacenter_node_id = 'empty-node-id-' || system_node_id 
WHERE datacenter_node_id = '';

-- Step 2: Add CHECK constraint to reject empty datacenter_node_id
-- Now that existing rows are fixed, we can enforce the constraint
ALTER TABLE datacenter_nodes 
ADD CONSTRAINT datacenter_node_id_not_empty 
CHECK (datacenter_node_id <> '');

-- Also add the same constraint to datacenter_node_identifiers for consistency
ALTER TABLE datacenter_node_identifiers 
ADD CONSTRAINT dni_datacenter_node_id_not_empty 
CHECK (datacenter_node_id <> '');

---- create above / drop below ----

-- Revert changes
ALTER TABLE datacenter_node_identifiers 
DROP CONSTRAINT IF EXISTS dni_datacenter_node_id_not_empty;

ALTER TABLE datacenter_nodes 
DROP CONSTRAINT IF EXISTS datacenter_node_id_not_empty;
