// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeFormatFiles writes files by path into a new directory and makes it the
// working directory.
func writeFormatFiles(t *testing.T, files map[string]string) {
	t.Helper()
	root := t.TempDir()
	for name, contents := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
}

func runFormat(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), append([]string{"scripts", "format"}, args...), &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func assertFile(t *testing.T, name, want string) {
	t.Helper()
	got, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s =\n%s\nwant\n%s", name, got, want)
	}
}

func TestRun_FormatRewritesUnformattedFiles(t *testing.T) {
	writeFormatFiles(t, map[string]string{"a.star": "x=[1,2]\n", "b.star": "y = 1\n"})
	stdout, stderr, err := runFormat(t)
	if err != nil {
		t.Fatalf("format error = %v, stderr = %q", err, stderr)
	}
	if stdout != "a.star\n" {
		t.Fatalf("stdout = %q, want only the changed file", stdout)
	}
	assertFile(t, "a.star", "x = [1, 2]\n")
	assertFile(t, "b.star", "y = 1\n")
}

func TestRun_FormatKeepsFStrings(t *testing.T) {
	writeFormatFiles(t, map[string]string{"f.star": `def f(d, name):
    a=f"{name}"
    b=rf"\d{name}"
    c=fr"\d{name}"
    e=f"{d["k"]}"
    g=foo(f"""x
{name}
""")
    h=[f"{name}",f"{name}"]
    return a if name else f'{a}'
`})
	if _, stderr, err := runFormat(t); err != nil {
		t.Fatalf("format error = %v, stderr = %q", err, stderr)
	}
	assertFile(t, "f.star", `def f(d, name):
    a = f"{name}"
    b = rf"\d{name}"
    c = fr"\d{name}"
    e = f"{d["k"]}"
    g = foo(f"""x
{name}
""")
    h = [f"{name}", f"{name}"]
    return a if name else f'{a}'
`)
}

func TestRun_FormatCheckChangesNothing(t *testing.T) {
	writeFormatFiles(t, map[string]string{"a.star": "x=1\n"})
	stdout, _, err := runFormat(t, "-check")
	if err == nil || !strings.Contains(err.Error(), "1 of 1 files need formatting") {
		t.Fatalf("format -check error = %v, want the file counted", err)
	}
	if stdout != "a.star\n" {
		t.Fatalf("stdout = %q, want the unformatted file", stdout)
	}
	assertFile(t, "a.star", "x=1\n")

	if _, _, err := runFormat(t); err != nil {
		t.Fatal(err)
	}
	if stdout, _, err := runFormat(t, "-check"); err != nil || stdout != "" {
		t.Fatalf("format -check on formatted files = %q, %v, want no output and no error", stdout, err)
	}
}

func TestRun_FormatReportsParseErrorsAndFormatsTheRest(t *testing.T) {
	writeFormatFiles(t, map[string]string{"a.star": "x=1\n", "bad.star": "x = (\n"})
	_, stderr, err := runFormat(t)
	if err == nil || !strings.Contains(err.Error(), "1 of 2 files failed to format") {
		t.Fatalf("format error = %v, want the failed file counted", err)
	}
	if !strings.Contains(stderr, "bad.star:2:1:") {
		t.Fatalf("stderr = %q, want the parse error position", stderr)
	}
	assertFile(t, "a.star", "x = 1\n")
}

func TestRun_FormatMatchesOnlyVisibleStarlarkFiles(t *testing.T) {
	writeFormatFiles(t, map[string]string{
		"top.star":               "x=1\n",
		"deep/er/down.star":      "x=1\n",
		"notes.py":               "x=1\n",
		"old.star.partial":       "x=1\n",
		".hidden/skip.star":      "x=1\n",
		".hidden/.deeper/s.star": "x=1\n",
		"deep/.cache/s.star":     "x=1\n",
	})
	stdout, _, err := runFormat(t)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(stdout)
	slices.Sort(got)
	if want := []string{filepath.FromSlash("deep/er/down.star"), "top.star"}; !slices.Equal(got, want) {
		t.Fatalf("formatted %v, want %v", got, want)
	}
	assertFile(t, ".hidden/skip.star", "x=1\n")

	if stdout, _, err := runFormat(t, ".hidden/**/*.star"); err != nil || stdout != filepath.FromSlash(".hidden/skip.star")+"\n" {
		t.Fatalf("format of a named hidden directory = %q, %v, want only its visible file", stdout, err)
	}

	for _, pattern := range []string{"*.py", "missing/**/*.star"} {
		if stdout, _, err := runFormat(t, pattern); err != nil || stdout != "" {
			t.Fatalf("format %q = %q, %v, want no output and no error", pattern, stdout, err)
		}
	}
}

func TestRun_FormatListsAFileMatchedTwiceOnce(t *testing.T) {
	writeFormatFiles(t, map[string]string{"a.star": "x=1\n"})
	if stdout, _, err := runFormat(t, "*.star", "a.star"); err != nil || stdout != "a.star\n" {
		t.Fatalf("format = %q, %v, want the file once", stdout, err)
	}
}

// Remediation Orchestrator's parser accepts while loops, which buildtools rejects, so the file
// is reported rather than crashing the run.
func TestRun_FormatReportsWhileLoops(t *testing.T) {
	writeFormatFiles(t, map[string]string{"w.star": "while x:\n  x=f\"{x}\"\n"})
	_, stderr, err := runFormat(t)
	if err == nil || !strings.HasPrefix(stderr, "w.star:1:") {
		t.Fatalf("format = %v, stderr = %q, want w.star reported", err, stderr)
	}
}

func TestRun_FormatDoesNotFollowSymlinks(t *testing.T) {
	writeFormatFiles(t, map[string]string{"real/a.star": "x=1\n"})
	if err := os.Symlink("real", "linked"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("real", "a.star"), "link.star"); err != nil {
		t.Fatal(err)
	}
	stdout, _, err := runFormat(t)
	if err != nil || stdout != filepath.FromSlash("real/a.star")+"\n" {
		t.Fatalf("format = %q, %v, want only the file outside symlinks", stdout, err)
	}
}

func TestRun_FormatKeepsFStringsInCRLFFiles(t *testing.T) {
	writeFormatFiles(t, map[string]string{"f.star": "a=1\r\nx=f\"\"\"{a}\r\nb\"\"\"\r\ny=f\"{a}\"\r\n"})
	if _, stderr, err := runFormat(t); err != nil {
		t.Fatalf("format error = %v, stderr = %q", err, stderr)
	}
	assertFile(t, "f.star", "a = 1\nx = f\"\"\"{a}\nb\"\"\"\ny = f\"{a}\"\n")
}

func TestRun_FormatHonorsCanceledContext(t *testing.T) {
	writeFormatFiles(t, map[string]string{"a.star": "x=1\n"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout bytes.Buffer
	err := run(ctx, []string{"scripts", "format"}, &stdout, &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) || stdout.Len() > 0 {
		t.Fatalf("format = %q, %v, want nothing formatted and context.Canceled", stdout.String(), err)
	}
	assertFile(t, "a.star", "x=1\n")
}

func TestRun_FormatRejectsNonPositiveJobs(t *testing.T) {
	writeFormatFiles(t, nil)
	if _, _, err := runFormat(t, "-jobs", "0"); err == nil {
		t.Fatal("format -jobs 0 error = nil, want error")
	}
}
