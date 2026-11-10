// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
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

func TestRunNeedsARoot(t *testing.T) {
	t.Setenv("BUILD_WORKSPACE_DIRECTORY", "")
	var stdout, stderr bytes.Buffer
	if code := Run(testTree(), nil, &stdout, &stderr); code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "--root is required when not invoked via bazel run") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunExitsTwoWhenTheTreeCannotBeRead(t *testing.T) {
	tree := testTree()
	tree.Root = "sub"
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
	}{
		"no modules directory":  {files: map[string]string{"sub/x/x.go": "package x\n"}, want: "read sub/modules (run from the workspace root or pass --root)"},
		"a file does not parse": {files: map[string]string{"sub/modules/modules.go": "package modules\n", "sub/x/x.go": "package x\n\nimport (\n"}, want: "parse sub/x/x.go"},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := Run(tree, []string{"--root", writeTree(t, tc.files), "--check"}, &stdout, &stderr); code != 2 {
				t.Fatalf("exit = %d, want 2; stdout %q stderr %q", code, stdout.String(), stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want %q", stderr.String(), tc.want)
			}
		})
	}
}

func TestRootFallsBackToBuildWorkspaceDirectory(t *testing.T) {
	root := writeTree(t, map[string]string{"modules/alpha/config.go": alphaConfig, "modules/alpha/init.go": alphaInit})
	t.Setenv("BUILD_WORKSPACE_DIRECTORY", root)
	var stdout, stderr bytes.Buffer
	if code := Run(testTree(), []string{"--check"}, &stdout, &stderr); code != 1 {
		t.Fatalf("exit = %d, want 1 for the missing list; stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "moduleaudit: 1 registering packages\n") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestCheckWritesNothingAndTheDefaultModeWritesTheList(t *testing.T) {
	root := writeTree(t, map[string]string{"modules/alpha/config.go": alphaConfig, "modules/alpha/init.go": alphaInit})
	list := filepath.Join(root, filepath.FromSlash(listFile))
	var stdout, stderr bytes.Buffer

	if code := Run(testTree(), []string{"--root", root, "--check"}, &stdout, &stderr); code != 1 {
		t.Fatalf("--check exit = %d, want 1", code)
	}
	if _, err := os.Stat(list); !os.IsNotExist(err) {
		t.Fatalf("--check must not write the list, stat err = %v", err)
	}

	stdout.Reset()
	if code := Run(testTree(), []string{"--root", root}, &stdout, &stderr); code != 0 {
		t.Fatalf("write exit = %d, want 0; stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "moduleaudit: wrote "+listFile) {
		t.Fatalf("stdout = %q", stdout.String())
	}
	written, err := os.ReadFile(list)
	if err != nil || !strings.Contains(string(written), `_ "`+alphaImport+`"`) {
		t.Fatalf("written list = %q, err %v", written, err)
	}

	if code := Run(testTree(), []string{"--root", root, "--check"}, &stdout, &stderr); code != 0 {
		t.Fatalf("--check after writing exit = %d, want 0", code)
	}
}
