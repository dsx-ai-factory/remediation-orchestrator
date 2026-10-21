-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- 3.0.0 fitness policies, kept whole as published. A published
-- (tenant_uuid, policy_id, policy_version) is never replaced.
CREATE TABLE fitness_policies (
    id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_uuid    UUID        NOT NULL,
    policy_id      TEXT        NOT NULL,
    policy_version TEXT        NOT NULL,
    content_hash   TEXT        NOT NULL,
    schema_version TEXT        NOT NULL,
    purpose        TEXT        NOT NULL,
    subject_type   TEXT        NOT NULL,
    source         TEXT,
    description    TEXT,
    document       JSONB       NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_uuid, policy_id, policy_version)
);

---- create above / drop below ----

DROP TABLE IF EXISTS fitness_policies;
