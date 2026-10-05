-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Track the hardware (datacenter node id / serial) behind each screentest event so that
-- get_status can resolve results by underlying hardware instead of hostname. Events
-- recorded before this column exists remain NULL and are not associated with hardware.

ALTER TABLE screentest_history ADD COLUMN datacenter_node_id TEXT;

CREATE INDEX idx_screentest_history_datacenter_node_id ON screentest_history(datacenter_node_id);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_history_datacenter_node_id;
ALTER TABLE screentest_history DROP COLUMN IF EXISTS datacenter_node_id;
