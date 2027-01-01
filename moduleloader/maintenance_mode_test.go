// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
)

// featureflags is the module both loaders hand the maintenance switch to.
var _ maintenanceModeManager = (*featureflags.Module)(nil)

type fakeMaintenanceModule struct {
	fakeModule
	called *string
	name   string
}

func (m fakeMaintenanceModule) SetMaintenanceMode(context.Context, bool, string) error {
	*m.called = m.name
	return nil
}

func TestFindMaintenanceModeSetter(t *testing.T) {
	t.Parallel()
	var called string
	manager := func(name string) modules.ModuleFeatures {
		return modules.ModuleFeatures{Name: name, Module: fakeMaintenanceModule{called: &called, name: name}}
	}
	plain := modules.ModuleFeatures{Name: "plain", Module: fakeModule{}}

	t.Run("one manager among other modules", func(t *testing.T) {
		setter, err := findMaintenanceModeSetter([]modules.ModuleFeatures{plain, manager("flags"), {Name: "unbuilt"}})
		if err != nil {
			t.Fatalf("findMaintenanceModeSetter: %v", err)
		}
		if setter == nil {
			t.Fatal("setter is nil, want the manager's")
		}
		if err := setter(t.Context(), true, "test"); err != nil || called != "flags" {
			t.Fatalf("setter called %q (err %v), want flags", called, err)
		}
	})
	t.Run("no manager", func(t *testing.T) {
		setter, err := findMaintenanceModeSetter([]modules.ModuleFeatures{plain})
		if err != nil || setter != nil {
			t.Fatalf("findMaintenanceModeSetter = (non-nil %t, %v), want (false, nil)", setter != nil, err)
		}
	})
	t.Run("two managers", func(t *testing.T) {
		_, err := findMaintenanceModeSetter([]modules.ModuleFeatures{manager("zeta"), plain, manager("alpha")})
		const want = "maintenance mode has more than one module to switch it: alpha, zeta"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	})
}

// The static loader hands the featureflags switch to the process when it
// builds featureflags itself. Not parallel: it runs the static loader, which
// reads the DynamicLoading global.
func TestStaticLoaderWiresTheMaintenanceModeSetter(t *testing.T) {
	result, err := loadStaticModulesFromTOMLForTest(t, "")
	if err != nil {
		t.Fatalf("static loader: %v", err)
	}
	if result.MaintenanceModeSetter == nil {
		t.Fatal("MaintenanceModeSetter is nil, want featureflags' setter")
	}
}
