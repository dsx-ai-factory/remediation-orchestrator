// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package metrics

// ModuleConfig is the per-tenant configuration parsed from the [metrics]
// TOML table. The metrics module is always-loaded by moduleloader regardless
// of whether this table is present, so the struct currently carries no
// fields — its job today is to give the onboarding wizard a stable JSON/TOML
// shape so dependents (e.g. slurm) can declare a dependency on "metrics"
// and have the dep-check find the section in the cumulative TOML.
type ModuleConfig struct{}

// Validate implements modules.ModuleConfig. The empty-table form is valid by
// construction; any future fields would gain real validation here.
func (mc ModuleConfig) Validate() error {
	return nil
}

// AutoLoad marks metrics as present on every tenant, because dependents load
// it as a hard dependency.
func (ModuleConfig) AutoLoad() bool { return true }
