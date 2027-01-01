// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
)

// Upload policy must not prevent ordinary ScreenTest activities from loading,
// or remove registrations needed to replay an earlier configuration.
func TestSharedStoreAllowlistMismatchDoesNotBlockModuleLoading(t *testing.T) {
	config := dynamicSlurmTestConfig + `
[modules.screentest]

[modules.http.auth.result_uploader]
token_url = "https://identity.example.com/token"
client_id = "synthetic-client"
client_secret = "synthetic-secret"
allowed_url_prefixes = ["https://replacement.example.com/api/v1/test-dispatch-results/"]

[modules.screentest.shared_result_store_publisher]
base_url = "https://previous.example.com?tenant=shared"
auth_profile = "result_uploader"
`
	for _, test := range []struct {
		name         string
		metadataOnly bool
	}{
		{name: "workflow reconstruction", metadataOnly: true},
		{name: "activity configuration"},
	} {
		t.Run(test.name, func(t *testing.T) {
			parsed, err := NewConfigFromTOML(config)
			if err != nil {
				t.Fatal(err)
			}
			infra := NoopModuleInfra()
			infra.Logger = slogt.New(t)
			if !test.metadataOnly {
				infra = activityDispatchInfra(infra)
			}
			loader := modules.NewLoader(moduleSpecs(parsed, infra)...)
			features, err := loader.LoadByName("screentest")
			if err != nil {
				t.Fatalf("upload policy prevented ScreenTest module loading: %v", err)
			}
			if _, ok := features.Workflows.Get(screentest.ScreenTestOrchestrationWorkflowName); !ok {
				t.Fatal("workflow reconstruction lost the screentest orchestration registration")
			}
			if _, ok := features.Activities.Get("record_event"); !ok {
				t.Fatal("upload policy prevented an ordinary ScreenTest activity from registering")
			}
		})
	}
}
