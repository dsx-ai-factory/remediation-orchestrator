-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add reason_set_by_user column to slurm_nodes table
-- Column is nullable since not all nodes will have a reason or a user who set it
ALTER TABLE slurm_nodes ADD COLUMN reason_set_by_user text;

---- create above / drop below ----

-- Remove reason_set_by_user column from slurm_nodes table
ALTER TABLE slurm_nodes DROP COLUMN reason_set_by_user;
