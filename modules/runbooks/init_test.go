// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/enroot"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/featureflags"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

// Both tenant and single-tenant loaders use this registered constructor. Keep
// Enroot optional for legacy configurations and validate references at loading.
func TestRegisteredConstructorLoadsOptionalEnroot(t *testing.T) {
	t.Parallel()
	registration, ok := modules.LookupConstruct("runbooks")
	if !ok {
		t.Fatal("runbooks is not registered")
	}
	for _, test := range []struct {
		name      string
		input     string
		enroot    bool
		wantError bool
	}{
		{name: "legacy without Enroot"},
		{name: "configured Enroot", input: screenTestContainerTOML, enroot: true},
		{name: "configuration without optional module", input: screenTestContainerTOML},
		{name: "invalid references", input: strings.ReplaceAll(screenTestContainerTOML, "CUSTOM_ENDPOINT", "invalid/private-value"), enroot: true, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var config ModuleConfig
			if _, err := toml.Decode(test.input, &config); err != nil {
				t.Fatal(err)
			}
			leaf := func(name string, mod scriptrt.Module) modules.ModuleSpec {
				return modules.ModuleSpec{Name: name, Load: func(*modules.Loader) (modules.ModuleFeatures, error) {
					if mod == nil {
						return modules.ModuleFeatures{}, modules.ErrDependencyNotConfigured
					}
					return modules.ModuleFeatures{Name: name, Module: mod}, nil
				}}
			}
			specs := []modules.ModuleSpec{
				leaf("command", &command.Module{}),
				leaf("noderegistry", &noderegistry.Module{}),
				leaf("featureflags", &featureflags.Module{}),
				leaf("objectstore", nil),
				leaf("filetransfer", nil),
				leaf("ssh", nil),
				leaf(enroot.ModuleName, nil),
			}
			dependency := &enroot.Module{}
			if test.enroot {
				specs = append(specs, leaf(enroot.ModuleName, dependency))
			}
			built, err := registration.Construct(&config, modules.NewLoader(specs...), modules.NoopInfra(), worker.NewMockWorker())
			if test.wantError {
				if err == nil || !strings.Contains(err.Error(), "screen_test_container") || strings.Contains(err.Error(), "invalid/private-value") {
					t.Fatalf("constructor error = %v, want sanitized configuration rejection", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			module := built.(*Module)
			if (test.enroot && module.enroot != dependency) || (!test.enroot && module.enroot != nil) {
				t.Fatal("constructor did not preserve the optional Enroot dependency")
			}
			if !reflect.DeepEqual(module.screenTestContainerConfig, config.ScreenTestContainer) {
				t.Fatal("constructor lost ScreenTest container references")
			}
			if config.ScreenTestContainer != nil && module.screenTestContainerConfig == config.ScreenTestContainer {
				t.Fatal("constructor retained mutable caller configuration")
			}
		})
	}
}
