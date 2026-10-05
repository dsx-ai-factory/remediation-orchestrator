-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE screentest_node_locks ADD COLUMN workflow_id TEXT;
-- add a check constraint to ensure that the run_id is not null for all new records, but don't validate for existing records
ALTER TABLE screentest_node_locks ADD CONSTRAINT screentest_node_locks_workflow_id_not_null CHECK (workflow_id IS NOT NULL) NOT VALID;
ALTER TABLE screentest_node_locks ADD CONSTRAINT screentest_node_locks_run_id_not_null CHECK (run_id IS NOT NULL) NOT VALID;
CREATE INDEX idx_screentest_node_locks_workflow_id_run_id ON screentest_node_locks(workflow_id, run_id);

---- create above / drop below ----

DROP INDEX idx_screentest_node_locks_workflow_id_run_id;
ALTER TABLE screentest_node_locks DROP CONSTRAINT screentest_node_locks_run_id_not_null;
ALTER TABLE screentest_node_locks DROP CONSTRAINT screentest_node_locks_workflow_id_not_null;
ALTER TABLE screentest_node_locks DROP COLUMN workflow_id;