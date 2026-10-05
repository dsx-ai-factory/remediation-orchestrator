-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Create dependency health table to track per-dependency up/down state per cluster
CREATE TABLE IF NOT EXISTS dependency_health (
    dependency_name TEXT NOT NULL,
    cluster_id      TEXT NOT NULL,
    is_down         BOOLEAN NOT NULL,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    consecutive_successes INTEGER NOT NULL DEFAULT 0,
    last_changed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (dependency_name, cluster_id)
);

-- Function and trigger to maintain last_changed_at ONLY when is_down changes
CREATE OR REPLACE FUNCTION update_dependency_health_last_changed_at()
RETURNS TRIGGER AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF NEW.is_down IS DISTINCT FROM OLD.is_down THEN
            NEW.last_changed_at = NOW();
        END IF;
    END IF;
    RETURN NEW;
END;
$$ language 'plpgsql';

CREATE TRIGGER trg_update_dependency_health_last_changed_at
    BEFORE UPDATE ON dependency_health
    FOR EACH ROW
    EXECUTE FUNCTION update_dependency_health_last_changed_at();

---- create above / drop below ----

DROP TRIGGER IF EXISTS trg_update_dependency_health_last_changed_at ON dependency_health;
DROP FUNCTION IF EXISTS update_dependency_health_last_changed_at();
DROP TABLE IF EXISTS dependency_health;
