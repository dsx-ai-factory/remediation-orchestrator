-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add datacenter_node_tags table to store tags for datacenter nodes
CREATE TABLE datacenter_node_tags (
    datacenter_node_id text NOT NULL,
    tag_name text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (datacenter_node_id, tag_name)
);

-- Create index for efficient lookups by tag_name
CREATE INDEX idx_datacenter_node_tags_tag_name ON datacenter_node_tags(tag_name);

---- create above / drop below ----

-- Drop the table and index
DROP INDEX IF EXISTS idx_datacenter_node_tags_tag_name;
DROP TABLE IF EXISTS datacenter_node_tags; 