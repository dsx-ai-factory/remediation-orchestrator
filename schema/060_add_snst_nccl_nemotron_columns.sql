-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add single node NCCL, NCCL loopback, and Nemotron test result columns
-- These columns store test results for additional screen test types

ALTER TABLE snst_insight 
ADD COLUMN IF NOT EXISTS single_node_nccl text,
ADD COLUMN IF NOT EXISTS single_node_nccl_loopback text,
ADD COLUMN IF NOT EXISTS single_node_nemotron text;

---- create above / drop below ----

ALTER TABLE snst_insight 
DROP COLUMN IF EXISTS single_node_nemotron,
DROP COLUMN IF EXISTS single_node_nccl_loopback,
DROP COLUMN IF EXISTS single_node_nccl;


