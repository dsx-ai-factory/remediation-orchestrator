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

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__script-test-case" {
		Run(nil)
		return
	}
	os.Exit(m.Run())
}

func TestRunScriptTests(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	// Mocked and filtered-out database tests must not consult the repository.
	t.Setenv("MAESTROCTL_POSTGRESQL_REPOSITORY", ":invalid")
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	file := filepath.Join(root, "example_test.star")
	source := `load("maestro_test", "test", "assert")
def test_pass():
    print("pass log")
    env = test.environment(mock_db=True, scripts={"example.star": "def answer():\n    return 42\n"})
    assert.eq(env.call("example.star", "answer").value, 42)
def test_fail():
    print("fail log")
    assert.eq(1, 2)
def test_database():
    test.environment(scripts={"example.star": "def answer():\n    return 42\n"})
`
	if err := os.WriteFile(file, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"scripts", "test", "--repository", root, "--jobs", "2", "--filter", "test_pass$", "example_test.star"}
	if err := run(t.Context(), args, &stdout, &stderr); err != nil || !strings.Contains(stdout.String(), "PASS example_test.star::test_pass") {
		t.Fatalf("%v\n%s\n%s", err, stdout.String(), stderr.String())
	}
	report := filepath.Join(root, "report.xml")
	stdout.Reset()
	if err := run(t.Context(), []string{"scripts", "test", "--repository", root, "--junit", report, "example_test.star"}, &stdout, &stderr); err == nil {
		t.Fatal("a failing case passed the run")
	}
	junit, readErr := os.ReadFile(report)
	if readErr != nil {
		t.Fatal(readErr)
	}
	// Passing cases' logs would push CI logs and JUnit reports past their size limits.
	for _, output := range []string{stdout.String(), string(junit)} {
		if strings.Contains(output, "pass log") || !strings.Contains(output, "fail log") {
			t.Fatalf("want only the failing case's log:\n%s", output)
		}
		if !strings.Contains(output, "MAESTROCTL_POSTGRESQL_REPOSITORY is not a valid URL") {
			t.Fatalf("missing database preparation failure:\n%s", output)
		}
	}
	for _, flags := range [][]string{{"--jobs", "0"}, {"--timeout", "0"}, {"--timeout", "-1s"}, {"--filter", "["}} {
		args := append([]string{"scripts", "test", "--repository", root}, flags...)
		args = append(args, "example_test.star")
		if err := run(t.Context(), args, &stdout, &stderr); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	if _, err := os.Stat(postgreSQLDirectory(cacheRoot)); !os.IsNotExist(err) {
		t.Fatalf("PostgreSQL cache was created: %v", err)
	}
}
