-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- circuit_breakers table stores the state and configuration of each circuit breaker.
CREATE TABLE IF NOT EXISTS circuit_breakers (
    script_name TEXT NOT NULL,
    workflow_name TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'CLOSED',
    generation BIGINT NOT NULL DEFAULT 1,
    tripped_at TIMESTAMPTZ,
    last_event_at TIMESTAMPTZ,
    PRIMARY KEY (script_name, workflow_name)
);

-- circuit_breaker_events table logs each event that is counted towards the circuit breaker's threshold.
CREATE TABLE IF NOT EXISTS circuit_breaker_events (
    id SERIAL PRIMARY KEY,
    script_name TEXT NOT NULL,
    workflow_name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    FOREIGN KEY (script_name, workflow_name) REFERENCES circuit_breakers(script_name, workflow_name) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_circuit_breaker_events_created_at ON circuit_breaker_events (created_at);
