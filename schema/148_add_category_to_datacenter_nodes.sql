-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE datacenter_nodes ADD COLUMN categories text[] NOT NULL DEFAULT '{}';

CREATE INDEX idx_datacenter_nodes_categories ON datacenter_nodes USING GIN(categories);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_datacenter_nodes_categories;
ALTER TABLE datacenter_nodes DROP COLUMN categories;
