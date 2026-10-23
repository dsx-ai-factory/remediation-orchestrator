-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE domains (
    cluster_id TEXT NOT NULL,
    name TEXT NOT NULL,
    state TEXT,
    metadata JSONB NOT NULL DEFAULT '{}',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ,
    CONSTRAINT pk_domains PRIMARY KEY (cluster_id, name)
);

---- create above / drop below ----

DROP TABLE IF EXISTS domains;
