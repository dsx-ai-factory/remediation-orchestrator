// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
