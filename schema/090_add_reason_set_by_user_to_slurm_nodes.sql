-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Add reason_set_by_user column to slurm_nodes table
-- Column is nullable since not all nodes will have a reason or a user who set it
ALTER TABLE slurm_nodes ADD COLUMN reason_set_by_user text;

---- create above / drop below ----

-- Remove reason_set_by_user column from slurm_nodes table
ALTER TABLE slurm_nodes DROP COLUMN reason_set_by_user;
