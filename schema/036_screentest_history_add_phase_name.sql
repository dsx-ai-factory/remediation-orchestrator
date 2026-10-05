-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

ALTER TABLE screentest_history ADD COLUMN phase_name TEXT;

CREATE INDEX idx_screentest_history_phase_name ON screentest_history(phase_name, hostname, occurred_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_history_phase_name;

ALTER TABLE screentest_history DROP COLUMN phase_name;
