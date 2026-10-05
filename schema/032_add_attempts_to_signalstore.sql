-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

alter table workflow_signals
add column first_attempted_at timestamptz default null;

alter table workflow_signals
add column attempts BIGINT default 0;

---- create above / drop below ----

alter table workflow_signals
drop column first_attempted_at;

alter table workflow_signals
drop column attempts;
