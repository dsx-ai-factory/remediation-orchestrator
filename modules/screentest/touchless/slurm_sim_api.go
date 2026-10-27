// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import "github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm"

// NewSlurmModuleAPI binds a loaded slurm module to SlurmAPI, as the registry
// entry's assembly does, so a harness can wrap the seam before assembling
func NewSlurmModuleAPI(slurmMod *slurm.Module) SlurmAPI {
	return slurmModuleAdapter{slurm: slurmMod}
}
