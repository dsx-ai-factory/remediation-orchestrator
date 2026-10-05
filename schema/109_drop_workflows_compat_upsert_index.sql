-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Drop the backward-compat unique index on workflows(script_name, workflow_name).
-- This index was added in 106 to allow old code's ON CONFLICT (script_name, workflow_name)
-- to keep working. Now that the Go queries use the 3-column PK (script_name, workflow_name, tenant_uuid),
-- this index blocks multitenant isolation (two tenants can't have the same workflow name).

DROP INDEX IF EXISTS idx_workflows_compat_upsert;

---- create above / drop below ----

CREATE UNIQUE INDEX IF NOT EXISTS idx_workflows_compat_upsert ON workflows(script_name, workflow_name);
