-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- New table matching the CSV structure from generate_report_v2.py
create table snst_insight (
    id integer primary key generated always as identity,
    created_at timestamptz,  -- From Spyglass API's created_at field
    updated_at timestamptz not null default now(),
    
    -- Basic info
    report_id integer not null unique,
    node text not null,
    host_id integer,
    
    -- Test results (all text to match CSV format with PASS/FAIL details)
    link_to_run text,
    status text not null,
    eud text,
    healthcheck text,
    single_node_nonmcpu text,
    range_node_nools text,
    range_node_nools_low_band text,
    
    -- NVSSVT tests
    nvssvt text,
    nvssvt_dgemm text,
    nvssvt_fma text,
    nvssvt_multichase text,
    nvssvt_stream text,
    nvssvt_l1l3 text,
    nvssvt_cublas text,
    nvssvt_nccl text,
    nvssvt_nvbandwidth text,
    nvssvt_fio text,
    
    -- Other tests
    multinode_perf text,
    multinode_nmse text,
    node_crashed text,
    logs text,
    
    -- Store raw JSON for reference
    raw_data jsonb not null,
    object_store_path text,
    nautobot_id text,
    
    -- Calculated summary fields for performance
    total_test_types integer not null default 0,
    total_failed integer not null default 0,
    failed_tests text
);

-- Index for faster lookups
create index idx_snst_insight_node on snst_insight(node);
create index idx_snst_insight_status on snst_insight(status);
create index idx_snst_insight_created_at on snst_insight(created_at);

---- create above / drop below ----

drop index if exists idx_snst_insight_created_at;
drop index if exists idx_snst_insight_status;
drop index if exists idx_snst_insight_node;
drop table snst_insight;

