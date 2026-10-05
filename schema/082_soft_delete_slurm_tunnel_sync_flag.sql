-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: LicenseRef-NvidiaProprietary
--
-- NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
-- property and proprietary rights in and to this material, related
-- documentation and any modifications thereto. Any use, reproduction,
-- disclosure or distribution of this material and related documentation
-- without an express license agreement from NVIDIA CORPORATION or
-- its affiliates is strictly prohibited.

-- Soft-delete feature flags from the removed notebookgo sync path.
-- Tunnel sync is now the only code path and no longer checks these flags.
UPDATE boolean_feature_flags
SET flag_value = false,
    deleted_at = NOW(),
    deleted_by = 'migration_082'
WHERE flag_name IN ('slurm_use_ssh_tunnel_sync', 'sync_slurm_with_notebook_go')
  AND deleted_at IS NULL;

---- create above / drop below ----

-- Restore the flags (un-delete)
UPDATE boolean_feature_flags
SET deleted_at = NULL,
    deleted_by = NULL
WHERE flag_name IN ('slurm_use_ssh_tunnel_sync', 'sync_slurm_with_notebook_go')
  AND deleted_by = 'migration_082';
