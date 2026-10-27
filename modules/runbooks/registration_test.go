// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks_test

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/runbooks"
)

func TestLoaderRegistration(t *testing.T) {
	r, ok := modules.LookupConstruct("runbooks")
	if !ok {
		t.Fatal("constructor missing")
	}
	if _, ok := r.NewConfig().(*runbooks.ModuleConfig); !ok {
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
	_, features, err := moduleloader.ConstructDocsRuntimeFromTOML(slogt.New(t), `[modules.featureflags]
[modules.noderegistry]
[modules.ssh]
user="operator"
allow_insecure_host_key=true
[modules.command]
default_timeout="30s"
execution_method="ssh"
[modules.runbooks]
maestro_group="operators"
healthcheck_script_path="/operator/health"
`)
	if err != nil {
		t.Fatal(err)
	}
	f := features["runbooks"]
	if _, ok := f.Module.(*runbooks.Module); !ok {
		t.Fatalf("module=%T", f.Module)
	}
	names := f.Activities.Names()
	if len(names) != 1 || names[0] != "publish_dcgm_result" {
		t.Fatalf("activities=%v", names)
	}
}
