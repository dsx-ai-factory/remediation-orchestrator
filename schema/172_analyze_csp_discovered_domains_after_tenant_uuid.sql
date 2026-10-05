-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Refresh planner statistics after tenant_uuid is added with a fast-path default.

ANALYZE public.csp_discovered_domain_snapshots;
ANALYZE public.csp_discovered_domains;

---- create above / drop below ----

-- One-way: planner statistics refresh has no schema rollback.
