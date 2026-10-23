-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Migrate noderegistry tags from separate table to array column
-- Add tags array column to datacenter_nodes
ALTER TABLE datacenter_nodes ADD COLUMN tags text[] DEFAULT ARRAY[]::text[] NOT NULL;

-- Create GIN index for efficient tag searches
CREATE INDEX idx_datacenter_nodes_tags ON datacenter_nodes USING GIN (tags);

-- Migrate existing tag data from datacenter_node_tags to the tags array
UPDATE datacenter_nodes 
SET tags = COALESCE(tag_data.tags, ARRAY[]::text[])
FROM (
    SELECT 
        datacenter_node_id,
        array_agg(tag_name ORDER BY tag_name) as tags
    FROM datacenter_node_tags
    GROUP BY datacenter_node_id
) AS tag_data
WHERE datacenter_nodes.datacenter_node_id = tag_data.datacenter_node_id;

-- Drop the old datacenter_node_tags table and its index
DROP INDEX IF EXISTS idx_datacenter_node_tags_tag_name;
DROP TABLE IF EXISTS datacenter_node_tags;

---- create above / drop below ----

-- Recreate the datacenter_node_tags table (reverse migration)
CREATE TABLE datacenter_node_tags (
    datacenter_node_id text NOT NULL,
    tag_name text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (datacenter_node_id, tag_name)
);

CREATE INDEX idx_datacenter_node_tags_tag_name ON datacenter_node_tags(tag_name);

-- Migrate tags back from array to separate table
INSERT INTO datacenter_node_tags (datacenter_node_id, tag_name)
SELECT 
    datacenter_node_id,
    unnest(tags) as tag_name
FROM datacenter_nodes
WHERE array_length(tags, 1) > 0;

-- Drop the array column and index
DROP INDEX IF EXISTS idx_datacenter_nodes_tags;
ALTER TABLE datacenter_nodes DROP COLUMN tags; 