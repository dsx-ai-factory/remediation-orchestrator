-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
