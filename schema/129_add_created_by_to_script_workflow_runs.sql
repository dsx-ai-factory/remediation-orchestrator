-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add optional created_by (user id) to the script_workflow_runs table (identity audit in manual workflows)

ALTER TABLE script_workflow_runs ADD COLUMN IF NOT EXISTS created_by TEXT;

---- create above / drop below ----

ALTER TABLE script_workflow_runs DROP COLUMN IF EXISTS created_by;
