-- SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
-- SPDX-License-Identifier: Apache-2.0

-- Soft-delete feature flags from removed slurm module code paths.
UPDATE boolean_feature_flags
SET flag_value = false,
    deleted_at = NOW(),
    deleted_by = 'migration_084'
WHERE flag_name IN ('slurm_use_scontrol_node_logic', 'knowledgegraph_slurm')
  AND deleted_at IS NULL;

---- create above / drop below ----

-- Restore the flags (un-delete)
UPDATE boolean_feature_flags
SET deleted_at = NULL,
    deleted_by = NULL
WHERE flag_name IN ('slurm_use_scontrol_node_logic', 'knowledgegraph_slurm')
  AND deleted_by = 'migration_084';
