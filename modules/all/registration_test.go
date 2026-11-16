// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package all_test

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/catalog"
)

// Production public binaries import this aggregate rather than individual modules.
func TestPublicAggregateModules(t *testing.T) {
	for _, name := range []string{
		"agent", "claim", "command", "featureflags", "history", "jira", "kv",
		"llm", "monitor", "nautobot", "nico", "noderegistry", "redfish",
		"screentest", "screentest_results", "scriptnoderegistrypopulator",
		"signalstore", "slack", "ssh", "syncnoderegistry", "touchless", "validation",
	} {
		count := 0
		for _, registered := range modules.RegisteredConstructs() {
			if registered.Name == name {
				count++
			}
		}
		if count != 1 {
			t.Errorf("constructors for %s = %d, want 1", name, count)
		}
	}
}

func TestLoggingAvailableWithoutConfiguration(t *testing.T) {
	_, features, err := moduleloader.ConstructDocsRuntimeFromTOML(slogt.New(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := features["logging"]; !ok {
		t.Fatal("logging missing without module configuration")
	}
}

// Metadata must track configuration registrations, not just package directories.
// Enumerating registrations does not construct modules or contact services.
func TestPublicCatalogCoversRegistrations(t *testing.T) {
	expected := map[string]bool{}
	for _, module := range modules.RegisteredConstructs() {
		expected["module:"+module.Name] = true
	}
	for _, family := range modules.RegisteredFamilies() {
		expected["family:"+family.Prefix] = true
	}
	for _, entry := range catalog.Entries() {
		key := entry.Kind + ":" + entry.Name
		if !expected[key] {
			t.Errorf("catalog has unregistered entry %s", key)
		}
		delete(expected, key)
	}
	for key := range expected {
		t.Errorf("catalog is missing %s", key)
	}
}
