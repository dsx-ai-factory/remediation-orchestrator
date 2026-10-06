// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package mcpserver

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
)

func TestModuleRegistryFromMap(t *testing.T) {
	historyMod := &history.Module{}
	reg := NewModuleRegistryFromMap(map[string]scriptrt.Module{
		"history": historyMod,
		// A nil entry models a module name present in config but not built;
		// the registry must report it as absent, not hand out a nil backend.
		"recidivism": nil,
	})

	got, ok := reg.GetModule("history")
	if !ok || got != scriptrt.Module(historyMod) {
		t.Errorf("GetModule(history) = (%v, %v), want the module instance", got, ok)
	}
	if _, ok := reg.GetModule("recidivism"); ok {
		t.Error("GetModule(recidivism) = present, want absent for a nil entry")
	}
	if _, ok := reg.GetModule("missing"); ok {
		t.Error("GetModule(missing) = present, want absent")
	}
}
