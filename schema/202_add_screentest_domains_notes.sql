-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- One shared, editable free-text note per screen-test domain, surfaced on the
-- Domains Summary page. A domain is identified only by its topology domain name
-- (there is no first-class domain row to reference), so notes are keyed on the
-- natural (tenant_uuid, domain_name) pair: exactly one note per domain, upserted
-- in place on that pair (see ON CONFLICT in domainnotes.Upsert). updated_by
-- records who last edited it; clearing the text deletes the row, so a present
-- row always carries text.
CREATE TABLE IF NOT EXISTS screentest_domains_notes (
    id                         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_uuid                UUID        NOT NULL,
    domain_name                TEXT        NOT NULL CHECK (domain_name <> ''),
    note                       TEXT        NOT NULL CHECK (note <> ''),
    updated_by                 TEXT        NOT NULL CHECK (updated_by <> ''),
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_uuid, domain_name)
);

---- create above / drop below ----

DROP TABLE IF EXISTS screentest_domains_notes;
