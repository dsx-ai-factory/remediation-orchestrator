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
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
)

// Populated by Bazel x_defs with the pinned PostgreSQL .txz and the CLI.
var (
	postgreSQLTxzPath string
	maestroctlPath    string
)

func TestInstallPostgreSQLHidesMalformedRepositoryCredentials(t *testing.T) {
	_, err := installPostgreSQL(t.Context(), io.Discard, "https://user:to/ken@mirror.example.com/maven2", t.TempDir(), postgreSQLPin{})
	if err == nil || strings.Contains(err.Error(), "to/ken") {
		t.Fatalf("got %v", err)
	}
}

func TestInstallPostgreSQLRunsScriptTests(t *testing.T) {
	txzPath, err := runfiles.Rlocation(postgreSQLTxzPath)
	if err != nil {
		t.Fatal(err)
	}
	txz, err := os.ReadFile(txzPath)
	if err != nil {
		t.Fatal(err)
	}
	var jar bytes.Buffer
	archive := zip.NewWriter(&jar)
	entry, err := archive.Create("postgres.txz")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write(txz); err != nil {
		t.Fatal(err)
	}
	if err = archive.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(jar.Bytes())
	pin := postgreSQLPin{artifact: "embedded-postgres-binaries-test", sha256: hex.EncodeToString(sum[:])}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, ok := r.BasicAuth(); !ok || user != "user" || password != "token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/maven2/io/zonky/test/postgres/embedded-postgres-binaries-test/16.8.0/embedded-postgres-binaries-test-16.8.0.jar" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(jar.Bytes())
	}))
	repository, err := url.Parse(server.URL + "/maven2")
	if err != nil {
		t.Fatal(err)
	}
	repository.User = url.UserPassword("user", "token")

	t.Run("wrong hash", func(t *testing.T) {
		cacheRoot := t.TempDir()
		wrong := postgreSQLPin{artifact: pin.artifact, sha256: strings.Repeat("0", 64)}
		if _, err = installPostgreSQL(t.Context(), io.Discard, repository.String(), cacheRoot, wrong); err == nil {
			t.Fatal("accepted a jar with the wrong hash")
		}
		var entries []os.DirEntry
		if entries, err = os.ReadDir(cacheRoot); err != nil || len(entries) != 0 {
			t.Fatalf("left %v in the cache: %v", entries, err)
		}
	})

	// The CLI below finds this tree through the user cache directory.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("MAESTROCTL_POSTGRESQL_REPOSITORY", "")
	cacheRoot, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	directory, err := installPostgreSQL(t.Context(), io.Discard, repository.String(), cacheRoot, pin)
	if err != nil {
		t.Fatal(err)
	}
	if directory != postgreSQLDirectory(cacheRoot) {
		t.Fatalf("installed into %s", directory)
	}
	info, err := os.Stat(filepath.Join(directory, "bin", "pg_ctl"))
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("pg_ctl is not executable: %v", err)
	}
	server.Close()
	again, err := installPostgreSQL(t.Context(), io.Discard, repository.String(), cacheRoot, pin)
	if err != nil || again != directory {
		t.Fatalf("cached install returned %s, %v", again, err)
	}

	root := t.TempDir()
	for name, content := range map[string]string{
		"maestro-repository.yaml":                               "schema_version: 1\n",
		"deployments/example/tenants/team/maestro.yaml":         "schema_version: 1\n",
		"deployments/example/tenants/team/scripts/example.star": "def answer():\n    return 42\n",
		"template_registry.bzl":                                 "TEMPLATE_NAMES = [\"generated\"]\nVARIANTS_DEFAULT = [\"team\"]\nTEMPLATE_VARIANTS = {}\nVARIANT_SCRIPT_DIRS = {\"team\": \"deployments/example/tenants/team/scripts\"}\n",
		"_configs/generated-default.config.star":                "GENERATED_VALUE = 7\n",
		"_templates/generated.template.star":                    "def value():\n    return GENERATED_VALUE\n",
		"tests/postgresql_test.star": `load("maestro_test", "test", "assert")
def test_plain():
    assert.eq(1 + 1, 2)
def test_database():
    env = test.environment(manifest="deployments/example/tenants/team/maestro.yaml")
    assert.eq(env.call("generated.star", "value").value, 7)
    env.sql.execute("create table marker (value bigint)")
    env.sql.execute("insert into marker values (42)")
    assert.eq(env.sql.query("select value from marker"), [{"value": 42}])
    env.call("example.star", "answer").replay()
`,
	} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cli, err := runfiles.Rlocation(maestroctlPath)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.CommandContext(t.Context(), cli, "scripts", "test", "--repository", root)
	command.Dir = t.TempDir()
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	for _, id := range []string{"tests/postgresql_test.star::test_plain", "tests/postgresql_test.star::test_database"} {
		if !strings.Contains(string(output), "PASS "+id) {
			t.Fatalf("%s did not pass:\n%s", id, output)
		}
	}
}
