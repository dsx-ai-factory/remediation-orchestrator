// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
			name:       "scalar exclusions",
			contents:   "schema_version: 1\nscripts:\n  exclude: '**/__tests__/**'\n",
			wantErrSub: "cannot unmarshal",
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

func TestParseManifest_Exclusions(t *testing.T) {
	manifest, err := ParseManifest([]byte(`schema_version: 1
scripts:
  exclude:
    - "**/__tests__/**"
    - "**/*_test.star"
`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"**/__tests__/**", "**/*_test.star"}; !reflect.DeepEqual(manifest.Scripts.Exclude, want) {
		t.Fatalf("exclusions = %v, want %v", manifest.Scripts.Exclude, want)
	}
}

func TestNormalizeManifest_RejectsInvalidExclusions(t *testing.T) {
	for _, pattern := range []string{"", "/tests/**", "../tests/**", "./tests/**", "tests/../**", "tests//**", `tests\**`, "tests:other/**", "tests/\x00/**", "[", "{tests,examples"} {
		t.Run(pattern, func(t *testing.T) {
			_, err := normalizeManifest(ScriptBundleManifest{
				SchemaVersion: ManifestSchemaVersion,
				Scripts:       ScriptSelection{Exclude: []string{pattern}},
			})
			if err == nil || !strings.Contains(err.Error(), "scripts.exclude") {
				t.Fatalf("normalizeManifest(exclude=%q) = %v, want exclusion error", pattern, err)
			}
		})
	}
}

func TestParseManifest_ExclusionTrailingSlashHint(t *testing.T) {
	tests := []struct {
		pattern string
		wantErr string
	}{
		{
			pattern: "abc/",
			wantErr: `scripts.exclude pattern "abc/" must not end with "/"; use "abc/**"`,
		},
		{
			pattern: "__tests__/",
			wantErr: `scripts.exclude pattern "__tests__/" must not end with "/"; use "__tests__/**"`,
		},
		{
			pattern: "**/__tests__/",
			wantErr: `scripts.exclude pattern "**/__tests__/" must not end with "/"; use "**/__tests__/**"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.pattern, func(t *testing.T) {
			_, err := ParseManifest([]byte("schema_version: 1\nscripts:\n  exclude: ['" + tc.pattern + "']\n"))
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("ParseManifest(exclude=%q) error = %v, want %q", tc.pattern, err, tc.wantErr)
			}
		})
	}
}
