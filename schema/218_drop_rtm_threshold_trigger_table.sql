-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

drop table rtm_threshold_trigger;

---- create above / drop below ----

create table rtm_threshold_trigger (
    cluster text not null,
    hostname text not null,
    threshold numeric not null,
    previously_exceeded boolean not null
);

create unique index idx_rtm_threshold_trigger_cluster_hostname_threshold
    on rtm_threshold_trigger (cluster, hostname, threshold);
