// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agent

import (
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/syntax"
)

func TestExtractParamCallsFromExpr(t *testing.T) {
	tests := []struct {
		name       string
		expr       string
		wantParams map[string][]string
		wantErr    bool
	}{
		{
			name: "simple param call",
			expr: `param("module", "key")`,
			wantParams: map[string][]string{
				"module": {"key"},
			},
		},
		{
			name: "nested param calls in function",
			expr: `module.function(param("mod1", "key1"), param("mod2", "key2"))`,
			wantParams: map[string][]string{
				"mod1": {"key1"},
				"mod2": {"key2"},
			},
		},
		{
			name: "param calls in list",
			expr: `[param("mod", "key1"), param("mod", "key2")]`,
			wantParams: map[string][]string{
				"mod": {"key1", "key2"},
			},
		},
		{
			name: "param calls in dict",
			expr: `{"a": param("mod1", "key1"), "b": param("mod2", "key2")}`,
			wantParams: map[string][]string{
				"mod1": {"key1"},
				"mod2": {"key2"},
			},
		},
		{
			name: "param in binary expression",
			expr: `param("mod1", "key1") + param("mod2", "key2")`,
			wantParams: map[string][]string{
				"mod1": {"key1"},
				"mod2": {"key2"},
			},
		},
		{
			name: "param in conditional",
			expr: `param("mod1", "key1") if condition else param("mod2", "key2")`,
			wantParams: map[string][]string{
				"mod1": {"key1"},
				"mod2": {"key2"},
			},
		},
		{
			name: "param in comprehension",
			expr: `[param("mod", "key") for i in range(3)]`,
			wantParams: map[string][]string{
				"mod": {"key"},
			},
		},
		{
			name:       "no param calls",
			expr:       `module.function("arg1", "arg2")`,
			wantParams: map[string][]string{},
		},
		{
			name: "duplicate param calls",
			expr: `func(param("mod", "key"), param("mod", "key"))`,
			wantParams: map[string][]string{
				"mod": {"key"},
			},
		},
		{
			name: "complex nested structure",
			expr: `module.call({"config": [param("cfg", "opt1"), param("cfg", "opt2")], "node": param("node", "id")})`,
			wantParams: map[string][]string{
				"cfg":  {"opt1", "opt2"},
				"node": {"id"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Parse the expression
			var fo syntax.FileOptions
			expr, err := fo.ParseExpr("test", tt.expr, 0)
			if err != nil {
				if !tt.wantErr {
					t.Fatalf("failed to parse expression: %v", err)
				}
				return
			}

			// Extract param calls
			gotParams := ExtractParamCallsFromExpr(expr)

			// Compare results
			if len(gotParams) != len(tt.wantParams) {
				t.Errorf("got %d modules, want %d", len(gotParams), len(tt.wantParams))
			}

			for module, wantKeys := range tt.wantParams {
				gotKeys, ok := gotParams[module]
				if !ok {
					t.Errorf("missing module %q", module)
					continue
				}

				if len(gotKeys) != len(wantKeys) {
					t.Errorf("module %q: got %d keys, want %d", module, len(gotKeys), len(wantKeys))
					t.Errorf("  got: %v", gotKeys)
					t.Errorf("  want: %v", wantKeys)
					continue
				}

				// Check each key
				keyMap := make(map[string]bool)
				for _, key := range wantKeys {
					keyMap[key] = true
				}
				for _, key := range gotKeys {
					if !keyMap[key] {
						t.Errorf("module %q: unexpected key %q", module, key)
					}
					delete(keyMap, key)
				}
				for key := range keyMap {
					t.Errorf("module %q: missing key %q", module, key)
				}
			}
		})
	}
}

func TestExtractParamCallsFromFile(t *testing.T) {
	tests := []struct {
		name       string
		source     string
		wantParams map[string][]string
		wantErr    bool
	}{
		{
			name: "function with param calls",
			source: `
def my_func():
	x = param("mod1", "key1")
	y = param("mod2", "key2")
	return x + y
`,
			wantParams: map[string][]string{
				"mod1": {"key1"},
				"mod2": {"key2"},
			},
		},
		{
			name: "multiple functions with params",
			source: `
def func1():
	return param("mod", "key1")

def func2():
	return param("mod", "key2")
`,
			wantParams: map[string][]string{
				"mod": {"key1", "key2"},
			},
		},
		{
			name: "top-level param calls",
			source: `
x = param("global", "config")
def func():
	return param("local", "value") + x
`,
			wantParams: map[string][]string{
				"global": {"config"},
				"local":  {"value"},
			},
		},
		{
			name: "param in nested function",
			source: `
def outer():
	def inner():
		return param("nested", "data")
	return inner()
`,
			wantParams: map[string][]string{
				"nested": {"data"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fo syntax.FileOptions
			file, err := fo.Parse("test.star", tt.source, 0)
			if err != nil {
				if !tt.wantErr {
					t.Fatalf("failed to parse source: %v", err)
				}
				return
			}

			gotParams, err := ExtractParamCallsFromFile(file)
			if err != nil {
				if !tt.wantErr {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}

			if tt.wantErr {
				t.Fatalf("expected error, got nil")
			}

			// Compare results
			if len(gotParams) != len(tt.wantParams) {
				t.Errorf("got %d modules, want %d", len(gotParams), len(tt.wantParams))
			}

			for module, wantKeys := range tt.wantParams {
				gotKeys, ok := gotParams[module]
				if !ok {
					t.Errorf("missing module %q", module)
					continue
				}

				if len(gotKeys) != len(wantKeys) {
					t.Errorf("module %q: got %d keys, want %d", module, len(gotKeys), len(wantKeys))
					continue
				}

				// Check each key
				keyMap := make(map[string]bool)
				for _, key := range wantKeys {
					keyMap[key] = true
				}
				for _, key := range gotKeys {
					if !keyMap[key] {
						t.Errorf("module %q: unexpected key %q", module, key)
					}
					delete(keyMap, key)
				}
				for key := range keyMap {
					t.Errorf("module %q: missing key %q", module, key)
				}
			}
		})
	}
}
