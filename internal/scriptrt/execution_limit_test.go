// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptrt

import (
	"strings"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

func TestMetadataValidationAllowsLargerFiniteSetup(t *testing.T) {
	contents := "def build_config():\n    total = 0\n    for value in range(300000):\n        total += value\n    return total\n\nresult = build_config()\n"
	thread := &starlark.Thread{}
	if _, err := starlark.ExecFileOptions(fileOptions, thread, "setup.star", contents, nil); err != nil {
		t.Fatal(err)
	}
	if steps := thread.ExecutionSteps(); steps <= 200_000 || steps >= 10_000_000 {
		t.Fatalf("fixture executed %d steps, want between 200000 and 10000000", steps)
	}
	for _, dependency := range []bool{false, true} {
		name := "root"
		rootContents := contents
		var dependencies map[string]*Script
		if dependency {
			name = "dependency"
			rootContents = `load("setup.star", "result")`
			dependencies = map[string]*Script{"setup.star": {Name: "setup.star", Contents: contents}}
		}
		t.Run(name, func(t *testing.T) {
			runtime := NewRuntime(slogt.New(t))
			_, err := runtime.LoadScript(
				&Script{Name: "root.star", Contents: rootContents},
				WithDependencyScripts(dependencies),
				WithMetadataValidationSession(),
			)
			if err != nil {
				t.Fatalf("finite setup failed metadata validation: %v", err)
			}
		})
	}
}

func TestMetadataValidationLimitAppliesToRootAndLoadedScripts(t *testing.T) {
	runtime := NewRuntime(slogt.New(t))
	// Spend steps between recursive calls so the larger budget does not exhaust the test process's stack.
	function := "def spin(value):\n    for _ in range(1000):\n        value += 1\n    return spin(value)\n"
	loop := function + "\nresult = spin(0)\n"
	tests := []struct {
		name         string
		contents     string
		dependencies map[string]*Script
		wantFile     string
	}{
		{name: "root", contents: loop, wantFile: "root.star"},
		{
			name:     "dependency",
			contents: `load("dependency.star", "result")`,
			dependencies: map[string]*Script{
				"dependency.star": {Name: "dependency.star", Contents: loop},
			},
			wantFile: "dependency.star",
		},
		{
			name:     "imported function",
			contents: "load(\"dependency.star\", \"spin\")\nresult = spin(0)\n",
			dependencies: map[string]*Script{
				"dependency.star": {Name: "dependency.star", Contents: function},
			},
			wantFile: "dependency.star",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := runtime.LoadScript(
				&Script{Name: "root.star", Contents: tt.contents},
				WithDependencyScripts(tt.dependencies),
				WithMetadataValidationSession(),
			)
			if err == nil {
				t.Fatalf("LoadScript() error = %v, want execution limit", err)
			}
			for _, want := range []string{
				"metadata validation exceeded the 10000000-step limit",
				`while executing "spin" at ` + tt.wantFile + ":",
				"Check for heavy initialization, large loops, or excessive recursion.",
				"Earlier call frames omitted.",
				"Traceback (most recent call last):",
				": in spin",
			} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
			if frames := strings.Count(err.Error(), ": in "); frames != 10 {
				t.Errorf("reported %d call frames, want the 10 most recent frames", frames)
			}
		})
	}
}

func TestMetadataValidationLimitIncludesCallers(t *testing.T) {
	contents := "def inner():\n    total = 0\n    for value in range(2000000):\n        total += value\n    return total\n\ndef outer():\n    return inner()\n\nresult = outer()\n"
	runtime := NewRuntime(slogt.New(t))
	_, err := runtime.LoadScript(&Script{Name: "root.star", Contents: contents}, WithMetadataValidationSession())
	if err == nil {
		t.Fatal("LoadScript() succeeded, want execution limit")
	}
	for _, want := range []string{`while executing "inner" at root.star:`, ": in <toplevel>", ": in outer", ": in inner"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "omitted") {
		t.Errorf("short call stack was truncated: %v", err)
	}
}
