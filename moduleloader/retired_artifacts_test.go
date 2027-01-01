// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"context"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

func TestLoadersIgnoreRetiredArtifactsConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		config string
	}{
		{name: "absent"},
		{name: "stale_table", config: "[modules.artifacts]\nremote_binary_dir = \"/tmp/retired\"\ncache_ttl = \"4h\"\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parsed, parseErr := NewConfigFromTOML(tc.config)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			if validateErr := ValidateConfiguredModuleConfigs(parsed); validateErr != nil {
				t.Fatal(validateErr)
			}
			for _, mode := range []string{"static", "dynamic"} {
				t.Run(mode, func(t *testing.T) {
					var runtime *scriptrt.Runtime
					if mode == "static" {
						loaded, loadErr := loadStaticModulesFromTOMLForTest(t, tc.config)
						if loadErr != nil {
							t.Fatal(loadErr)
						}
						runtime = scriptrt.NewRuntime(slogt.New(t))
						runtime.LoadModules(loaded.Modules)
					} else {
						var loadErr error
						runtime, _, loadErr = constructRuntimeFromParsedTOML(slogt.New(t), parsed, NoopModuleInfra())
						if loadErr != nil {
							t.Fatal(loadErr)
						}
					}
					if _, workingErr := runtime.LoadScript(&scriptrt.Script{Name: "working.star", Contents: `value = json.encode({"ready": True})`}); workingErr != nil {
						t.Fatal(workingErr)
					}
					_, retiredErr := runtime.LoadScript(&scriptrt.Script{Name: "retired.star", Contents: `value = artifacts`})
					if retiredErr == nil || !strings.Contains(retiredErr.Error(), "undefined: artifacts") {
						t.Fatalf("retired namespace load error = %v, want undefined artifacts", retiredErr)
					}
				})
			}
			build, err := buildDynamicActivity("", tc.config, NoopModuleInfra())
			if err != nil {
				t.Fatal(err)
			}
			ctx := scriptrt.WithFileSourceRegistry(context.Background(), build.fileSources)
			_, err = scriptrt.NewFile("retired-binary", "artifacts", "retired-checksum").Open(ctx)
			if err == nil || !strings.Contains(err.Error(), "not registered") {
				t.Fatalf("retired source open error = %v, want unregistered source", err)
			}
		})
	}
}
