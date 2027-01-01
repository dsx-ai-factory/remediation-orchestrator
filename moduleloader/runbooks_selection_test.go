// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/runbooks"
)

func TestRunbooksLoaderSelection(t *testing.T) {
	r, ok := modules.LookupConstruct("runbooks")
	if !ok {
		t.Fatal("constructor missing")
	}
	if _, configOK := r.NewConfig().(*runbooks.ModuleConfig); !configOK {
		t.Fatalf("config=%T", r.NewConfig())
	}
	count := 0
	for _, r := range modules.RegisteredConstructs() {
		if r.Name == "runbooks" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("constructors=%d", count)
	}
	config := `[modules.featureflags]
[modules.noderegistry]
[modules.ssh]
user="operator"
allow_insecure_host_key=true
[modules.command]
default_timeout="30s"
execution_method="ssh"
[modules.runbooks]
maestro_group="operators"
`
	_, features, err := ConstructDocsRuntimeFromTOML(slogt.New(t), config)
	if err != nil {
		t.Fatal(err)
	}
	f := features["runbooks"]
	if _, moduleOK := f.Module.(*runbooks.Module); !moduleOK {
		t.Fatalf("dynamic module=%T", f.Module)
	}
	names := f.Activities.Names()
	if len(names) != 1 || names[0] != "publish_dcgm_result" {
		t.Fatalf("activities=%v", names)
	}
	loaded, err := loadStaticModulesFromTOMLForTest(t, config)
	if err != nil {
		t.Fatal(err)
	}
	m, ok := loaded.Modules.GetModule("runbooks")
	if !ok {
		t.Fatal("static module missing")
	}
	if _, ok := m.(*runbooks.Module); !ok {
		t.Fatalf("static module=%T", m)
	}
}
