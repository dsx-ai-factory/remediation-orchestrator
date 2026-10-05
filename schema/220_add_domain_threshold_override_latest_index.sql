-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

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
