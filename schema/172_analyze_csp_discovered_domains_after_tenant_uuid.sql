-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Refresh planner statistics after tenant_uuid is added with a fast-path default.

ANALYZE public.csp_discovered_domain_snapshots;
ANALYZE public.csp_discovered_domains;

---- create above / drop below ----

-- One-way: planner statistics refresh has no schema rollback.
