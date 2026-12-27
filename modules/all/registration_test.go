// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package all_test

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

// Production public binaries import this aggregate rather than individual modules.
func TestPublicAggregateModules(t *testing.T) {
	for _, name := range []string{
		"agent", "breakfix", "claim", "command", "featureflags", "history", "jira", "kv",
		"llm", "monitor", "nautobot", "nico", "noderegistry", "redfish",
		"screentest", "screentest_results", "screentestfact", "scriptnoderegistrypopulator",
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

func TestScreenTestFactLoadsWithoutScreenTest(t *testing.T) {
	_, features, err := moduleloader.ConstructDocsRuntimeFromTOML(slogt.New(t), `
[modules.screentestfact]
`)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := features["screentestfact"]; !ok {
		t.Error("screentestfact missing from configured runtime")
	}
	if _, ok := features["screentest"]; ok {
		t.Error("screentest loaded without configuration")
	}
}
