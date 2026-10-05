-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Archival updates script rows without firing the traffic policy's ON DELETE cascade.
DELETE FROM script_versions_config AS policy
USING scripts AS script
WHERE policy.script_id = script.id
  AND policy.tenant_uuid = script.tenant_uuid
  AND policy.script_name = script.name
  AND script.archived_at IS NOT NULL;

---- create above / drop below ----

-- Do not restore traffic policies for archived scripts.
