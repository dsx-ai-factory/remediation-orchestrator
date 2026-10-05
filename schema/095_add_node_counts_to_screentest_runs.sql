-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE screentest_runs
    ADD COLUMN IF NOT EXISTS passed_node_count INTEGER,
    ADD COLUMN IF NOT EXISTS failed_node_count INTEGER;

---- create above / drop below ----

ALTER TABLE screentest_runs
    DROP COLUMN IF EXISTS passed_node_count,
    DROP COLUMN IF EXISTS failed_node_count;
