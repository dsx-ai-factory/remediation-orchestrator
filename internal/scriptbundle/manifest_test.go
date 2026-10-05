// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundle

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseManifest_DefaultsAndCanonicalizes(t *testing.T) {
	manifest, err := ParseManifest([]byte(`schema_version: 1
compatibility:
  required_modules:
    - temporal
    - noderegistry
`))
	if err != nil {
		t.Fatalf("ParseManifest() error = %v", err)
	}

	want := ScriptBundleManifest{
		SchemaVersion: ManifestSchemaVersion,
		Scripts: ScriptSelection{
			Root: DefaultScriptsRoot,
		},
		Compatibility: ScriptBundleCompatibility{
			RequiredModules: []string{"noderegistry", "temporal"},
		},
	}
	if !reflect.DeepEqual(manifest, want) {
		t.Fatalf("ParseManifest() = %#v, want %#v", manifest, want)
	}
}

func TestParseManifest_StrictYAML(t *testing.T) {
	tests := []struct {
		name       string
		contents   string
		wantErrSub string
	}{
		{
			name: "unknown field",
			contents: `schema_version: 1
unknown: true
`,
			wantErrSub: "field unknown not found",
		},
		{
			name: "duplicate field",
			contents: `schema_version: 1
schema_version: 1
`,
			wantErrSub: "mapping key \"schema_version\" already defined",
		},
		{
			name: "multiple documents",
			contents: `schema_version: 1
---
schema_version: 1
`,
			wantErrSub: "exactly one YAML document",
		},
		{
			name:       "unsupported schema",
			contents:   "schema_version: 2\n",
			wantErrSub: "unsupported manifest schema_version 2",
		},
		{
			name: "duplicate module",
			contents: `schema_version: 1
compatibility:
  required_modules: [temporal, temporal]
`,
			wantErrSub: "duplicate required module",
		},
		{
			name: "removed maestro version field",
			contents: `schema_version: 1
compatibility:
  maestro_version: ">=1.0.0"
`,
			wantErrSub: "field maestro_version not found",
		},
		{
			name: "unknown nested field",
			contents: `schema_version: 1
scripts:
  directory: scripts
`,
			wantErrSub: "field directory not found",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseManifest([]byte(test.contents))
			if err == nil || !strings.Contains(err.Error(), test.wantErrSub) {
				t.Fatalf("ParseManifest() error = %v, want containing %q", err, test.wantErrSub)
			}
		})
	}
}

func TestParseManifest_RejectsInvalidUTF8(t *testing.T) {
	_, err := ParseManifest([]byte{
		's', 'c', 'h', 'e', 'm', 'a', '_', 'v', 'e', 'r', 's', 'i', 'o', 'n', ':', ' ',
		'1', '\n', '#', ' ', 0xff,
	})
	if err == nil || !strings.Contains(err.Error(), "valid UTF-8") {
		t.Fatalf("ParseManifest() error = %v, want UTF-8 error", err)
	}
}

func TestParseManifest_RejectsOversizedManifest(t *testing.T) {
	_, err := ParseManifest([]byte(strings.Repeat("#", maxManifestBytes+1)))
	if err == nil || !strings.Contains(err.Error(), "exceeds 65536 bytes") {
		t.Fatalf("ParseManifest() error = %v, want manifest size error", err)
	}
}

func TestNormalizeManifest_RejectsUnsafeRoot(t *testing.T) {
	roots := []string{
		"/scripts",
		"../scripts",
		"scripts/../other",
		"./scripts",
		"scripts//nested",
		`Scripts\Nested`,
		"script.star",
		"scripts:alternate",
		"scripts/\x00nested",
	}
	for _, root := range roots {
		t.Run(root, func(t *testing.T) {
			_, err := normalizeManifest(ScriptBundleManifest{
				SchemaVersion: ManifestSchemaVersion,
				Scripts:       ScriptSelection{Root: root},
			})
			if err == nil {
				t.Fatalf("normalizeManifest(root=%q) error = nil, want error", root)
			}
		})
	}
}

func TestNormalizeManifest_RejectsAmbiguousCompatibilityText(t *testing.T) {
	tests := []ScriptBundleCompatibility{
		{RequiredModules: []string{""}},
		{RequiredModules: []string{"temporal\n"}},
	}
	for _, compatibility := range tests {
		_, err := normalizeManifest(ScriptBundleManifest{
			SchemaVersion: ManifestSchemaVersion,
			Scripts:       ScriptSelection{Root: DefaultScriptsRoot},
			Compatibility: compatibility,
		})
		if err == nil {
			t.Fatalf("normalizeManifest(%#v) error = nil, want error", compatibility)
		}
	}
}
