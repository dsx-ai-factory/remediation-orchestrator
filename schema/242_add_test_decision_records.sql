-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- 3.x test decision records, kept whole as their producers posted them. A record names
-- itself, so it is kept under its record_id, once per tenant; the columns beside the
-- document are the fields that identify it and relate it to other records. A record is
-- kept even when it does not match its schema, so the fields it may lack are nullable.
CREATE TABLE test_decision_records (
    id                      UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_uuid             UUID        NOT NULL,
    record_id               TEXT        NOT NULL,
    content_hash            TEXT        NOT NULL,
    schema_version          TEXT        NOT NULL,
    correlation_id          TEXT,
    framework_name          TEXT,
    framework_version       TEXT,
    -- The framework's own run_id and parent_run_id, not Temporal RunIDs.
    producer_run_id         TEXT,
    parent_run_id           TEXT,
    retry_record_ids        TEXT[],
    supersession_record_ids TEXT[],
    -- Every field the producer sent, including those the contract does not define.
    document                JSONB       NOT NULL,
    -- The places the document does not match its schema; never a reason the record was
    -- refused. Empty when it matches.
    violations              JSONB       NOT NULL,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- A record_id names one record within a tenant; ingest's insert conflicts on this.
    UNIQUE (tenant_uuid, record_id)
);

---- create above / drop below ----

DROP TABLE IF EXISTS test_decision_records;
