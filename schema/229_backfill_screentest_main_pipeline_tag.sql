-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Before pipeline-specific tags existed, the production pipeline was identified
-- by the shared touchless tag while the canary added e2e_v3_canary. Preserve
-- those historical production runs under the new positive identity.
INSERT INTO screentest_tags (tenant_uuid, value)
SELECT DISTINCT touchless_tag.tenant_uuid, 'main'
FROM screentest_tags AS touchless_tag
WHERE touchless_tag.value = 'e2e_touchless_pipeline'
ON CONFLICT (tenant_uuid, value) DO NOTHING;

INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id)
SELECT touchless_run.tenant_uuid, touchless_run.run_id, main_tag.id
FROM screentest_run_tag AS touchless_run
JOIN screentest_tags AS touchless_tag
  ON touchless_tag.tenant_uuid = touchless_run.tenant_uuid
 AND touchless_tag.id = touchless_run.tag_id
 AND touchless_tag.value = 'e2e_touchless_pipeline'
JOIN screentest_tags AS main_tag
  ON main_tag.tenant_uuid = touchless_run.tenant_uuid
 AND main_tag.value = 'main'
WHERE NOT EXISTS (
    SELECT 1
    FROM screentest_run_tag AS canary_run
    JOIN screentest_tags AS canary_tag
      ON canary_tag.tenant_uuid = canary_run.tenant_uuid
     AND canary_tag.id = canary_run.tag_id
    WHERE canary_run.tenant_uuid = touchless_run.tenant_uuid
      AND canary_run.run_id = touchless_run.run_id
      AND canary_tag.value = 'e2e_v3_canary'
)
ON CONFLICT (tenant_uuid, run_id, tag_id) DO NOTHING;

---- create above / drop below ----

-- This is a one-way data enrichment. Removing main on rollback could delete a
-- tag that was attached by the pipeline after this migration was first applied.
SELECT 1;
