-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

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
