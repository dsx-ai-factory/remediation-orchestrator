-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

CREATE TABLE rtm_threshold_trigger (
    cluster text not null,
    hostname text not null,
    threshold numeric not null,
    previously_exceeded boolean not null
);

CREATE UNIQUE INDEX idx_rtm_threshold_trigger_cluster_hostname_threshold ON rtm_threshold_trigger (cluster, hostname, threshold);

---- create above / drop below ----

DROP INDEX idx_rtm_threshold_trigger_cluster_hostname_threshold;
DROP TABLE rtm_threshold_trigger;
