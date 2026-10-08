-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- 3.x dispatch messages, kept whole as their requesters posted them. Ingest refuses a
-- message that does not match its schema.
CREATE TABLE test_dispatch_messages (
    id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_uuid       UUID        NOT NULL,
    message_id        TEXT        NOT NULL,
    content_hash      TEXT        NOT NULL,
    schema_version    TEXT        NOT NULL,
    -- Shared with the test decision records that answer the message.
    correlation_id    TEXT        NOT NULL,
    kind              TEXT        NOT NULL,
    sender            TEXT        NOT NULL,
    sent_at           TIMESTAMPTZ NOT NULL,
    -- NULL when the message names no framework.
    framework_name    TEXT,
    -- Every field the requester sent, including those the contract does not define.
    document          JSONB       NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- A message_id names one message within a tenant; ingest's insert conflicts on this.
    UNIQUE (tenant_uuid, message_id)
);

-- The table is new and empty, so the indexes need no CONCURRENTLY.
CREATE INDEX idx_test_dispatch_messages_tenant_received
    ON test_dispatch_messages (tenant_uuid, created_at DESC, id DESC);

CREATE INDEX idx_test_dispatch_messages_tenant_correlation
    ON test_dispatch_messages (tenant_uuid, correlation_id, created_at DESC);

---- create above / drop below ----

DROP TABLE IF EXISTS test_dispatch_messages;
