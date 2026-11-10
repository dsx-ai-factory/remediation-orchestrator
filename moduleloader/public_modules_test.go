// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"testing"

	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

func TestPublicModuleAvailability(t *testing.T) {
	parsed, err := NewConfigFromTOMLForWorkflow(`
[modules.truant]
[modules.jirasm_example]
[modules.jsmassets_example]
[modules.grafana]
[modules.healthmonitor]
[modules.maestro]
[modules.modelrec]
[modules.jira]
`)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, spec := range moduleSpecs(parsed, NoopModuleInfra()) {
		if names[spec.Name] {
			t.Fatalf("duplicate public module %q", spec.Name)
		}
		names[spec.Name] = true
	}
	for _, name := range []string{
		"truant", "jirasm_example", "jsmassets_example", "grafana",
		"healthmonitor", "maestro", "modelrec",
	} {
		if names[name] {
			t.Errorf("removed module %q is available", name)
		}
	}
	for _, name := range []string{
		"agent", "claim", "command", "featureflags", "history", "jira", "kv",
		"llm", "monitor", "nautobot", "nico", "noderegistry", "redfish",
		"scriptnoderegistrypopulator",
		"signalstore", "slack", "ssh", "syncnoderegistry", "validation",
	} {
		if !names[name] {
			t.Errorf("public module %q is unavailable", name)
		}
	}
}
