// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

func TestLookup(t *testing.T) {
	for _, tc := range []struct{ name, kind, key string }{
		{"llm", "module", "llm"},
		{"llm_local", "family", "llm"},
		{"bcm_primary", "family", "bcm_"},
		{"objectstore_reports", "family", "objectstore_"},
		{"screentest_results", "module", "screentest_results"},
	} {
		got, ok := Lookup(tc.name)
		if !ok || got.Kind != tc.kind || got.Name != tc.key || got.Lifecycle != DefaultLifecycle {
			t.Errorf("Lookup(%q) = %+v, %v", tc.name, got, ok)
		}
	}
	e, ok := Lookup("unknown_extension")
	if ok || e.Lifecycle != DefaultLifecycle {
		t.Fatalf("unknown extension = %+v, %v", e, ok)
	}
}

func TestRegistrationWithoutOverride(t *testing.T) {
	modules.RegisterConstruct("catalog_test_new", func(_ *testConfig, _ *modules.Loader, _ modules.Infra, _ worker.Worker) (scriptrt.Module, error) {
		panic("documentation must not construct modules")
	})
	entry, ok := Lookup("catalog_test_new")
	if !ok || entry.Lifecycle != DefaultLifecycle || entry.Label() != "No external setup documented" || entry.Source != "modules/catalog" {
		t.Fatalf("new registration = %+v, %v", entry, ok)
	}
}

func TestAliasedConfigurationSources(t *testing.T) {
	for name, source := range map[string]string{"lakehouse": "modules/lakehouse", "testing": "modules/scripttesting", "screentest_results": "modules/screentest/results"} {
		entry, ok := Lookup(name)
		if !ok || entry.Source != source || entry.Guide != source {
			t.Errorf("%s = %+v, %v", name, entry, ok)
		}
	}
}

type testConfig struct{}

func (testConfig) Validate() error { return nil }

func TestLifecycleOverrides(t *testing.T) {
	original := overrides
	t.Cleanup(func() { overrides = original })
	for _, lifecycle := range []string{"", "experimental", "production", "deprecated"} {
		overrides = mustDecode([]byte(`[{"name":"llm","kind":"module","lifecycle":"` + lifecycle + `","reason":"Documented conditions","guide":"modules/llm"}]`))
		entry, ok := Lookup("llm")
		expected := lifecycle
		if expected == "" {
			expected = DefaultLifecycle
		}
		if !ok || entry.Lifecycle != expected {
			t.Fatalf("lifecycle %q = %+v, %v", lifecycle, entry, ok)
		}
	}
}

func TestRejectInvalidMetadata(t *testing.T) {
	for _, mutate := range []func(*Entry){
		func(e *Entry) { e.Name = "" }, func(e *Entry) { e.Kind = "directory" },
		func(e *Entry) { e.ExternalSetup = "ready" }, func(e *Entry) { e.Lifecycle = "stable" },
		func(e *Entry) { e.Lifecycle = "production"; e.Guide = "" },
	} {
		t.Run("invalid", func(t *testing.T) {
			e := overrides[0]
			mutate(&e)
			raw, err := json.Marshal([]Entry{e})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if recover() == nil {
					t.Error("invalid metadata accepted")
				}
			}()
			mustDecode(raw)
		})
	}
}
