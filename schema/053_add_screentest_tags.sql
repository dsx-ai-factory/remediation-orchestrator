-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE EXTENSION IF NOT EXISTS citext;

ALTER TABLE screentest_runs DROP COLUMN tags;

CREATE TABLE screentest_tags (
    id BIGSERIAL PRIMARY KEY,
    value CITEXT NOT NULL UNIQUE CHECK (value ~ '^[a-zA-Z0-9_.=:-]+$'), -- only alphanumeric, underscore, period, equals, colon
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_screentest_tags_value ON screentest_tags(value);

CREATE TABLE screentest_run_tag (
    run_id TEXT NOT NULL REFERENCES screentest_runs(run_id) ON DELETE CASCADE,
    tag_id BIGINT NOT NULL REFERENCES screentest_tags(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (run_id, tag_id)
);
CREATE INDEX idx_screentest_run_tag_tag_id ON screentest_run_tag(tag_id);

---- create above / drop below ----

DROP INDEX idx_screentest_tags_value;
DROP TABLE screentest_tags;
DROP TABLE screentest_run_tag;
ALTER TABLE screentest_runs ADD COLUMN tags text[] DEFAULT ARRAY[]::text[];