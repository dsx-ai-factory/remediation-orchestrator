-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add the 'configuring' status used by the onboarding wizard's two-phase
-- tenant create flow. A tenant in 'configuring' has been created from the
-- General step but does not yet have an active config; the wizard accumulates
-- per-module config across multiple steps before /finalize flips the tenant
-- to its post-create live status. Worker and module-loaded paths exclude
-- 'configuring' tenants by default (see internal/tenantstore and
-- moduleloader/module_schedule_sync.go).
ALTER TYPE tenant_status ADD VALUE IF NOT EXISTS 'configuring';

---- create above / drop below ----

SELECT 'NOOP'; -- An added value cannot be removed
