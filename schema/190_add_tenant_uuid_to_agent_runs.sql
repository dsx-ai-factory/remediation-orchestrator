-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- PostgreSQL stores the constant default as metadata, so existing rows become
-- default-owned and NOT NULL requires no table rewrite or validation scan.

ALTER TABLE agent_runs
    ADD COLUMN tenant_uuid uuid NOT NULL
        DEFAULT '00000000-0000-0000-0000-000000000001';

---- create above / drop below ----

ALTER TABLE agent_runs
    DROP COLUMN tenant_uuid;
