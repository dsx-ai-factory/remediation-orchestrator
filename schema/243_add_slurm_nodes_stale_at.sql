-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- When a workflow last marked the node stale, so a sync that read Slurm before
-- the mark leaves it stale. Rows marked before this column existed carry NULL.
ALTER TABLE slurm_nodes ADD COLUMN stale_at timestamptz;

---- create above / drop below ----

ALTER TABLE slurm_nodes DROP COLUMN stale_at;
