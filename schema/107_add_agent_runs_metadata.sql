-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add debug_metadata JSONB column to agent_runs for storing arbitrary
-- key-value data alongside each agent run (e.g. diagnostic recommendation context).

ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS debug_metadata JSONB NULL;

---- create above / drop below ----

ALTER TABLE agent_runs DROP COLUMN IF EXISTS debug_metadata;
