-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

CREATE INDEX screentest_runs_created_at_idx ON screentest_runs (created_at DESC);
CREATE INDEX screentest_runs_script_entrypoint_idx ON screentest_runs (script_name, entrypoint_name);
CREATE INDEX screentest_runs_status_idx ON screentest_runs (status);

---- create above / drop below ----

DROP INDEX IF EXISTS screentest_runs_created_at_idx;
DROP INDEX IF EXISTS screentest_runs_script_entrypoint_idx;
DROP INDEX IF EXISTS screentest_runs_status_idx;
