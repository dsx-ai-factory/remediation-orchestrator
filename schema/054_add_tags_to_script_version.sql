-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

ALTER TABLE scripts 
ADD COLUMN tags TEXT[] DEFAULT ARRAY[]::TEXT[] NOT NULL;

CREATE INDEX idx_scripts_tags ON scripts USING GIN (tags);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_scripts_tags;
ALTER TABLE scripts DROP COLUMN tags;
