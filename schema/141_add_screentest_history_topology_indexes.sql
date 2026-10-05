-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add an index for the screentest topology table.
--
-- The topology table reads the latest screentest history state for many
-- hostnames on each page load. This index supports the latest-by-hostname
-- lookup used by GetLatestHistoryEvents.

CREATE INDEX IF NOT EXISTS idx_screentest_history_hostname_occurred_at ON screentest_history(hostname, occurred_at DESC);

---- create above / drop below ----

DROP INDEX IF EXISTS idx_screentest_history_hostname_occurred_at;
