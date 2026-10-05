// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import "testing"

func TestModuleConfig_WithDefaultsLeavesModelUnset(t *testing.T) {
	cfg := (ModuleConfig{}).WithDefaults()

	if cfg.DefaultCapability != "standard" {
		t.Errorf("DefaultCapability = %q, want standard", cfg.DefaultCapability)
	}
	if cfg.DefaultModel != "" {
		t.Errorf("DefaultModel = %q, want no implicit model", cfg.DefaultModel)
	}
}
