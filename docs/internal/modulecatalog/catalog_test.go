// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package modulecatalog

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
)

func TestPublicInventoryHasEffectiveLifecycle(t *testing.T) {
	var families []string
	for _, family := range modules.RegisteredFamilies() {
		families = append(families, family.Prefix)
	}
	entries, err := Parse(metadata, modules.RegisteredNames(), families)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := len(entries), len(modules.RegisteredNames())+len(families); got != want {
		t.Fatalf("catalog has %d entries, want all %d registrations", got, want)
	}
	for name, want := range map[string]Lifecycle{"llm": Experimental, "screentest": Experimental, "runbooks": Deprecated, "insights": Deprecated, "datainsight": Deprecated} {
		entry, ok := Lookup(entries, name)
		if !ok || entry.Lifecycle != want {
			t.Errorf("%s lifecycle = %q, want %q", name, entry.Lifecycle, want)
		}
	}
}

func TestRejectsInvalidMetadataAndRegistrationDrift(t *testing.T) {
	for _, tc := range []struct {
		name, data      string
		names, families []string
	}{
		{"unknown lifecycle", `[{"name":"llm","lifecycle":"Documented setup"}]`, []string{"llm"}, nil},
		{"whitespace lifecycle", `[{"name":"llm","lifecycle":" "}]`, []string{"llm"}, nil},
		{"unknown module", `[{"name":"retired","lifecycle":"Experimental"}]`, []string{"llm"}, nil},
		{"duplicate", `[{"name":"llm","lifecycle":"Experimental"},{"name":"llm","lifecycle":"Experimental"}]`, []string{"llm"}, nil},
		{"family drift", `[{"name":"llm","lifecycle":"Experimental"}]`, nil, []string{"llm"}},
		{"deprecated without guidance", `[{"name":"llm","lifecycle":"Deprecated"}]`, []string{"llm"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse([]byte(tc.data), tc.names, tc.families); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestMissingOverridesInheritExperimental(t *testing.T) {
	entries, err := Parse([]byte(`[{"name":"documented","prerequisites":"A configured service"}]`), []string{"new_module", "documented", "extension"}, []string{"new_family_"})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("catalog omitted registrations: %+v", entries)
	}
	for _, name := range []string{"new_module", "documented", "extension", "new_family_instance"} {
		got, ok := Lookup(entries, name)
		if !ok || got.Lifecycle != Experimental {
			t.Errorf("%s = %q, want Experimental", name, got.Lifecycle)
		}
	}
	documented, _ := Lookup(entries, "documented")
	if documented.Prerequisites != "A configured service" {
		t.Fatal("inherited lifecycle discarded prerequisites")
	}
	if _, ok := Lookup(entries, "unregistered"); ok {
		t.Fatal("unregistered name inherited a lifecycle")
	}
}

func TestExactRegistrationsDoNotInheritFamilyOverrides(t *testing.T) {
	entries, err := Parse([]byte(`[{"name":"llm","lifecycle":"Deprecated","guidance":"Use the replacement"},{"name":"llm","family":true,"lifecycle":"Stable"}]`), []string{"llm", "llm_custom"}, []string{"llm"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]Lifecycle{"llm": Deprecated, "llm_fast": Stable, "llm_custom": Experimental} {
		got, ok := Lookup(entries, name)
		if !ok || got.Lifecycle != want {
			t.Errorf("%s = %q, want %q", name, got.Lifecycle, want)
		}
	}
}

func TestCatalogIsCurrent(t *testing.T) {
	if catalogRunfilePath == "" {
		t.Skip("Bazel supplies catalog fixture")
	}
	rf, err := runfiles.New()
	if err != nil {
		t.Fatal(err)
	}
	path, err := rf.Rlocation(catalogRunfilePath)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != Markdown(entries) {
		t.Fatal("MODULES.md is stale: regenerate with genstarlarkreference -catalog-only -out-catalog=MODULES.md")
	}
}

func TestMetadataJSONRoundTripAndSharedNotice(t *testing.T) {
	entries, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(entries)
	if err != nil || !json.Valid(data) {
		t.Fatalf("invalid metadata JSON: %v", err)
	}
	for _, name := range []string{"runbooks", "insights", "datainsight"} {
		entry, _ := Lookup(entries, name)
		notice := Notice(entry)
		if !strings.Contains(Markdown(entries), notice) || !strings.Contains(notice, "Retained as an implementation reference for future replacement modules.") || !strings.Contains(notice, "No removal release is scheduled.") {
			t.Errorf("%s catalog entry lost shared deprecation guidance", name)
		}
	}
}

var catalogRunfilePath string
