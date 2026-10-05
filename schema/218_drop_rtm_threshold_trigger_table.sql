-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
