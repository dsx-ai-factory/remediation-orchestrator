-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Archival updates script rows without firing the traffic policy's ON DELETE cascade.
DELETE FROM script_versions_config AS policy
USING scripts AS script
WHERE policy.script_id = script.id
  AND policy.tenant_uuid = script.tenant_uuid
  AND policy.script_name = script.name
  AND script.archived_at IS NOT NULL;

---- create above / drop below ----

-- Do not restore traffic policies for archived scripts.
