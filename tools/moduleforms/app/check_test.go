// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const formPath = "modules/alpha/form_generated.go"

// writeTree writes files under a new workspace root that holds the modules
// directory.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, testTree.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, src := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func runTool(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Run(testTree, args, &out, &errOut)
	return code, out.String(), errOut.String()
}

// formFileIn returns the form file under root, or "" when there is none. An
// empty file reads as "(empty)", so a test can tell it from a deleted one.
func formFileIn(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(formPath)))
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err == nil && len(b) == 0 {
		return "(empty)"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRunExitCodes(t *testing.T) {
	brokenRule := configSrc(valueField("string `form:\"requried\"`"), "")
	for name, tc := range map[string]struct {
		files  map[string]string // nil leaves out the modules directory
		args   []string
		code   int
		output string
	}{
		"an unknown flag":            {files: map[string]string{}, args: []string{"--bogus"}, code: 2, output: "flag provided but not defined: -bogus"},
		"no modules directory":       {args: []string{"--check"}, code: 2, output: "moduleforms: read modules (run from the workspace root or pass --root)"},
		"a file that does not parse": {files: map[string]string{alphaPath: "package alpha\n\nimport (\n"}, args: []string{"--check"}, code: 2, output: "moduleforms: parse modules/alpha/config.go"},
		"a form path that is a directory": {
			files: map[string]string{alphaPath: alphaConfig, formPath + "/keep.txt": ""},
			code:  2, output: "form_generated.go: is a directory",
		},
		"a broken rule":              {files: map[string]string{alphaPath: brokenRule}, code: 1, output: `modules/alpha/config.go:10: unknown form option "requried"`},
		"a missing form under check": {files: map[string]string{alphaPath: alphaConfig}, args: []string{"--check"}, code: 1, output: formPath + ": the form file is missing. Regenerate the forms."},
		"a stale form under check":   {files: map[string]string{alphaPath: alphaConfig, formPath: "// old\n"}, args: []string{"--check"}, code: 1, output: formPath + ": the form file is stale. Regenerate the forms."},
		"a current tree":             {files: map[string]string{alphaPath: alphaConfig, formPath: alphaFormFile}, args: []string{"--check"}, code: 0},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if tc.files != nil {
				root = writeTree(t, tc.files)
			}
			code, stdout, stderr := runTool(append([]string{"--root", root}, tc.args...)...)
			if code != tc.code {
				t.Fatalf("exit = %d, want %d; stdout %q stderr %q", code, tc.code, stdout, stderr)
			}
			if !strings.Contains(stdout+stderr, tc.output) || (tc.output == "" && stdout+stderr != "") {
				t.Fatalf("output %q, want %q", stdout+stderr, tc.output)
			}
		})
	}
}

func TestRunNeedsARoot(t *testing.T) {
	t.Setenv("BUILD_WORKSPACE_DIRECTORY", "")
	if code, _, stderr := runTool("--check"); code != 2 || stderr != "moduleforms: --root is required when not invoked via bazel run\n" {
		t.Fatalf("exit %d stderr %q", code, stderr)
	}
}

func TestRootFallsBackToBuildWorkspaceDirectory(t *testing.T) {
	t.Setenv("BUILD_WORKSPACE_DIRECTORY", writeTree(t, map[string]string{alphaPath: alphaConfig, formPath: alphaFormFile}))
	if code, stdout, stderr := runTool("--check"); code != 0 {
		t.Fatalf("exit %d stdout %q stderr %q", code, stdout, stderr)
	}
}

// TestRunExitCodes pins the exit code and message; this pins that --check
// leaves the tree as it found it.
func TestCheckWritesNothing(t *testing.T) {
	stale := writeTree(t, map[string]string{alphaPath: alphaConfig, formPath: "// old\n"})
	runTool("--root", stale, "--check")
	if got := formFileIn(t, stale); got != "// old\n" {
		t.Fatalf("--check rewrote the stale form to %q", got)
	}
	missing := writeTree(t, map[string]string{alphaPath: alphaConfig})
	runTool("--root", missing, "--check")
	if got := formFileIn(t, missing); got != "" {
		t.Fatalf("--check wrote the missing form:\n%s", got)
	}
}

func TestGenerateDeletesAFormThatLostItsTitle(t *testing.T) {
	root := writeTree(t, map[string]string{alphaPath: alphaConfig})
	if code, stdout, _ := runTool("--root", root); code != 0 || stdout != "moduleforms: wrote "+formPath+"\n" {
		t.Fatalf("first run: exit %d stdout %q", code, stdout)
	}
	if got := formFileIn(t, root); got != alphaFormFile {
		t.Fatalf("wrote:\n%s\nwant:\n%s", got, alphaFormFile)
	}
	if code, stdout, _ := runTool("--root", root); code != 0 || stdout != "" {
		t.Fatalf("a current form must stay as it is: exit %d stdout %q", code, stdout)
	}

	untitled := "package alpha\n\n// ModuleConfig configures alpha.\ntype ModuleConfig struct {\n\tEndpoint string\n}\n"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(alphaPath)), []byte(untitled), 0o644); err != nil {
		t.Fatal(err)
	}
	want := formPath + ": no config in this package has a title, so the form file must go. Regenerate the forms.\n"
	if code, stdout, _ := runTool("--root", root, "--check"); code != 1 || stdout != want || formFileIn(t, root) == "" {
		t.Fatalf("--check: exit %d stdout %q; want the finding and the file kept", code, stdout)
	}
	if code, stdout, _ := runTool("--root", root); code != 0 || stdout != "moduleforms: deleted "+formPath+"\n" || formFileIn(t, root) != "" {
		t.Fatalf("write: exit %d stdout %q; want the form deleted", code, stdout)
	}
}

func TestBrokenPackageKeepsItsFormFileWhileTheOthersWrite(t *testing.T) {
	// alpha sorts first, so a broken package that stopped the run would leave
	// beta unwritten.
	root := writeTree(t, map[string]string{
		alphaPath:                configSrc(valueField("string `form:\"requried\"`"), ""),
		formPath:                 "// old\n",
		"modules/beta/config.go": "package beta\n\n//moduleforms:title Beta\ntype ModuleConfig struct{}\n",
	})
	code, stdout, _ := runTool("--root", root)
	if code != 1 || strings.Contains(stdout, "wrote "+formPath) || !strings.Contains(stdout, `unknown form option "requried"`) ||
		!strings.Contains(stdout, "moduleforms: wrote modules/beta/form_generated.go") {
		t.Fatalf("exit %d stdout %q; want the finding, beta written and alpha left alone", code, stdout)
	}
	if got := formFileIn(t, root); got != "// old\n" {
		t.Fatalf("a package that breaks a rule must keep its form file, got %q", got)
	}
}

func TestGenerateSkipsTestsAndHiddenDirectories(t *testing.T) {
	titled := "package x\n\n//moduleforms:title X\ntype ModuleConfig struct{}\n"
	changes, findings, err := generate(memFS(map[string]string{
		"modules/alpha/config.go":      "package alpha\n\ntype ModuleConfig struct{}\n",
		"modules/alpha/config_test.go": titled,
		"modules/alpha/notes.txt":      "not Go",
		"modules/alpha/testdata/x.go":  titled,
		"modules/.cache/x.go":          titled,
		"modules/_scratch/x.go":        titled,
	}), testTree)
	if err != nil || len(changes) != 0 || len(findings) != 0 {
		t.Fatalf("err %v, changes %+v, findings %v; want nothing read outside package sources", err, changes, findings)
	}
}
