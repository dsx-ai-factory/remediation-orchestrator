-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Smoke-test results table: stores the latest result per
-- (tenant_uuid, config_id, workflow_id) tuple. Rows are always tied to a
-- specific tenant_configs row so that re-running smoke tests against a new
-- config version produces a distinct set of rows while preserving the prior
-- config's results until cascade-deleted with its tenant_configs row.
--
-- workflow_id is the Temporal workflow id, which equals the registry's
-- smoke-test id (e.g. "ssh.connectivity"); we collapse the two so callers
-- don't have to plumb a separate identifier. module_name is denormalized
-- off the smoke-test registry so that listing rows by module for the
-- wizard does not require parsing the TOML or joining against any
-- in-memory registry.
--
-- Logs are not persisted here; callers fetch them from Temporal using
-- (workflow_id, run_id). run_id is the Temporal run id of the latest
-- execution, which changes per run and is what callers need to fetch logs
-- or link to the Temporal UI.
create table tenant_module_smoke_tests (
    tenant_uuid uuid not null references tenants(uuid) on delete cascade,
    config_id bigint not null references tenant_configs(id) on delete cascade,
    workflow_id text not null,
    module_name text not null,
    status text not null,                              -- 'pending' | 'passed' | 'failed' | 'skipped'
    message text not null default '',
    details_json jsonb,
    evidence_url text,
    run_id text,                                       -- Temporal run id of the latest execution
    inputs_json jsonb,                                 -- snapshot of caller inputs, excluding secrets
    ran_by text,
    ran_at timestamptz not null default now(),
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    primary key (tenant_uuid, config_id, workflow_id)
);

create index tenant_module_smoke_tests_by_config on tenant_module_smoke_tests (config_id);

---- create above / drop below ----

drop index if exists tenant_module_smoke_tests_by_config;
drop table if exists tenant_module_smoke_tests;
