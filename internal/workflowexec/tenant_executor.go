// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workflowexec

import "fmt"

// Mode controls whether the startup-configured executor treats the default
// tenant as an implicit compatibility tenant or a normally scoped tenant.
type Mode string

const (
	ModeSingle Mode = "single"
	ModeMulti  Mode = "multi"
)

// TenantExecutor applies the startup-configured tenant policy before starting a
// workflow. Tenant identity remains request-scoped; mode does not.
type TenantExecutor struct {
	mode Mode
}

// NewTenantExecutor constructs a tenant workflow executor for the Remediation Orchestrator process.
// Mode is checked when an execution first resolves its tenant.
func NewTenantExecutor(mode Mode) *TenantExecutor {
	return &TenantExecutor{mode: mode}
}

// MustTenantExecutor enforces constructor wiring for components that cannot
// return an error. The executor is a startup dependency; silently creating a
// single-tenant fallback could leave a multitenant process unscoped.
func MustTenantExecutor(executor *TenantExecutor) *TenantExecutor {
	if executor == nil {
		panic("tenant workflow executor is required")
	}
	return executor
}

// ModeForDynamicLoading is the temporary startup mapping used until module
// loading is always dynamic and tenant mode has its own configuration.
func ModeForDynamicLoading(enabled bool) Mode {
	if enabled {
		return ModeMulti
	}
	return ModeSingle
}

func validateMode(mode Mode) error {
	switch mode {
	case ModeSingle, ModeMulti:
		return nil
	default:
		return fmt.Errorf("unknown tenant mode %q", mode)
	}
}
