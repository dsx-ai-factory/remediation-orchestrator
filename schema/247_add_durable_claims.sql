-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE TABLE durable_claims (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    pool_name text NOT NULL UNIQUE,
    identity text NOT NULL,
    workflow_id text NOT NULL DEFAULT '',
    run_id text NOT NULL DEFAULT '',
    incident_key text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    attempt_window_started_at timestamptz NOT NULL DEFAULT now(),
    max_attempts integer NOT NULL CHECK (max_attempts > 0),
    attempt_window_us bigint NOT NULL CHECK (attempt_window_us > 0),
    cooldown_us bigint NOT NULL CHECK (cooldown_us > 0),
    cooldown_until timestamptz,
    last_completed_workflow_id text NOT NULL DEFAULT '',
    last_completed_run_id text NOT NULL DEFAULT '',
    last_completed_incident_key text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT durable_claim_owner CHECK (
        (workflow_id = '' AND run_id = '' AND incident_key = '') OR
        (workflow_id <> '' AND run_id <> '' AND incident_key <> '')
    )
);

---- create above / drop below ----

DROP TABLE durable_claims;
