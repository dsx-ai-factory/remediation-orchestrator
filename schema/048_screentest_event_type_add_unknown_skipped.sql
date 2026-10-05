-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Add UNKNOWN and SKIPPED to screentest_event_type enum
-- Note: Adding enum values is irreversible in PostgreSQL; drop section is a no-op.

ALTER TYPE screentest_event_type ADD VALUE IF NOT EXISTS 'UNKNOWN';
ALTER TYPE screentest_event_type ADD VALUE IF NOT EXISTS 'SKIPPED';

---- create above / drop below ----

-- No-op on drop; enum values cannot be removed in PostgreSQL



