// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"log/slog"
	"testing"
)

func TestModules_GetModule(t *testing.T) {
	mod := ModuleFunc("test module", func(s *Session, l *slog.Logger) StarDict {
		return StarDict{}
	})
	modules := NewModules(WithModule("mymod", mod))

	got, ok := modules.GetModule("mymod")
	if !ok {
		t.Fatal("GetModule(\"mymod\"): want ok=true, got false")
	}
	if got != mod {
		t.Errorf("GetModule(\"mymod\"): want same module instance, got %p", got)
	}

	_, ok = modules.GetModule("nonexistent")
	if ok {
		t.Error("GetModule(\"nonexistent\"): want ok=false, got true")
	}
}
