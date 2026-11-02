-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- 3.0.0 fitness decision records, kept whole as the fitness decision endpoint wrote
-- them. A decision is never edited; a new decision is a new record_id.
CREATE TABLE fitness_decision_records (
    id                  UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_uuid         UUID        NOT NULL,
    record_id           TEXT        NOT NULL,
    content_hash        TEXT        NOT NULL,
    schema_version      TEXT        NOT NULL,
    policy_id           TEXT        NOT NULL,
    policy_version      TEXT        NOT NULL,
    subject_type        TEXT        NOT NULL,
    -- The subject's identifiers as TARGET_ID_TYPE:target_id, so the decisions about a
    -- unit are found the way its records and dispatch messages are.
    subject_identifiers TEXT[]      NOT NULL,
    fitness_verdict     TEXT        NOT NULL,
    decided_at          TIMESTAMPTZ NOT NULL,
    document            JSONB       NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (tenant_uuid, record_id)
);

-- The table is new and empty, so the indexes need no CONCURRENTLY.
CREATE INDEX idx_fitness_decision_records_tenant_decided
    ON fitness_decision_records (tenant_uuid, decided_at DESC, id DESC);

-- btree_gin, created with the target_identifiers indexes, lets the tenant column sit in
-- the same GIN index as the array.
CREATE INDEX idx_fitness_decision_records_subject_identifiers
    ON fitness_decision_records USING GIN (tenant_uuid, subject_identifiers);

---- create above / drop below ----

DROP TABLE IF EXISTS fitness_decision_records;
