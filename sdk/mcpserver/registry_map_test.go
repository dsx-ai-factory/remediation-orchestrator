// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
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
