-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Records no longer supersede one another: a record_id is posted once, and nothing reads
-- supersession_record_ids. A record that names them still holds them in its document.
ALTER TABLE test_decision_records DROP COLUMN supersession_record_ids;

---- create above / drop below ----

ALTER TABLE test_decision_records ADD COLUMN supersession_record_ids TEXT[];
