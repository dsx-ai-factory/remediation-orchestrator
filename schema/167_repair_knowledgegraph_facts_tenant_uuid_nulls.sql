-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

DO $$
BEGIN
    IF EXISTS (
        SELECT 1
        FROM pg_attribute
        WHERE attrelid = 'knowledgegraph_facts'::regclass
          AND attname = 'tenant_uuid'
          AND NOT attisdropped
          AND NOT attnotnull
    ) THEN
        -- Historical knowledge graph rows without a tenant belong to the default
        -- tenant; this migration does not infer ownership from producer tables.
        UPDATE knowledgegraph_facts
        SET tenant_uuid = '00000000-0000-0000-0000-000000000001'
        WHERE tenant_uuid IS NULL;
    END IF;
END $$;

---- create above / drop below ----
