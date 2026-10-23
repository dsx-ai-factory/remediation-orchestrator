-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

---- tern: disable-tx ----

-- DISTINCT ON reads the newest created override for each phase in one domain.
-- Lifecycle updates change updated_at, so it cannot identify override generations.
DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_domain_threshold_overrides_domain_latest;

CREATE INDEX CONCURRENTLY idx_screentest_pipeline_domain_threshold_overrides_domain_latest
    ON screentest_pipeline_domain_threshold_overrides (
        tenant_uuid,
        script_name,
        entrypoint_name,
        domain_name,
        phase,
        id DESC
    );

---- create above / drop below ----

---- tern: disable-tx ----

DROP INDEX CONCURRENTLY IF EXISTS idx_screentest_pipeline_domain_threshold_overrides_domain_latest;
