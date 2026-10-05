-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE screentest_pipeline_notification_state (
    tenant_uuid         UUID        NOT NULL,
    channel             TEXT        NOT NULL,
    script_name         TEXT        NOT NULL,
    entrypoint_name     TEXT        NOT NULL,
    notification_key    TEXT        NOT NULL,
    payload_hash        TEXT        NOT NULL,
    node_hostnames      TEXT[]      NOT NULL DEFAULT '{}',
    pipeline_run_id BIGINT      NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (tenant_uuid, channel, script_name, entrypoint_name, notification_key)
);

---- create above / drop below ----

DROP TABLE IF EXISTS screentest_pipeline_notification_state;
