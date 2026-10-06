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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/version"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
)

const testManifest = `schema_version: 1
scripts:
  root: scripts
`

const testScript = "value = 1\n"

func TestRun_Version(t *testing.T) {
	original := [3]string{version.Version, version.Revision, version.Date}
	t.Cleanup(func() { version.Version, version.Revision, version.Date = original[0], original[1], original[2] })
	version.Version, version.Revision, version.Date = "v1.2.3", "abc123", "2026-09-23T00:00:00Z"

	var stdout bytes.Buffer
	if err := run(context.Background(), []string{"--version"}, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "maestroctl v1.2.3 (revision abc123, built 2026-09-23T00:00:00Z)\n"; got != want {
		t.Fatalf("version output = %q, want %q", got, want)
	}
}

func TestRun_HelpSucceeds(t *testing.T) {
	var stderr bytes.Buffer
	if err := run(context.Background(), []string{"scripts", "plan", "-h"}, &bytes.Buffer{}, &stderr); err != nil {
		t.Fatalf("run(scripts plan -h) error = %v", err)
	}
	if !strings.Contains(stderr.String(), "maestroctl scripts plan [-repository DIR]") {
		t.Fatalf("help output = %q, want the plan usage", stderr.String())
	}
}

func TestRun_ValidateWritesResults(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	results := filepath.Join(t.TempDir(), "results")
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	if err := run(
		context.Background(),
		[]string{"scripts", "validate", "-repository", root, "-deployments", testDeployments, "-results", results},
		&stdout,
		&stderr,
	); err != nil {
		t.Fatalf("run(validate) error = %v, stderr = %q", err, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), "validate: site/edge\nValid bundle: 1 script, ") {
		t.Fatalf("validate output = %q", stdout.String())
	}
	digest := strings.TrimSpace(strings.TrimPrefix(stdout.String(), "validate: site/edge\nValid bundle: 1 script, "))
	if _, err := scriptbundle.ParseDigest(digest); err != nil {
		t.Fatalf("validate digest %q is invalid: %v", digest, err)
	}

	contents, err := os.ReadFile(filepath.Join(results, "site", "edge", "validation.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result validationOutput
	if err := json.Unmarshal(contents, &result); err != nil {
		t.Fatalf("Unmarshal(validation.json) error = %v; contents = %q", err, contents)
	}
	if !result.Valid ||
		result.OutputSchemaVersion != validationOutputSchemaVersion ||
		result.ManifestSchemaVersion != scriptbundle.ManifestSchemaVersion ||
		result.ScriptCount != 1 || len(result.Scripts) != 1 ||
		result.Scripts[0] != "example.star" {
		t.Fatalf("validation result = %#v", result)
	}
	if result.BundleDigest.String() != digest {
		t.Fatalf("JSON digest = %q, text digest = %q", result.BundleDigest, digest)
	}
}

func TestRun_ValidateFinishesOtherTenantsAfterFailure(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/bad", "site/good")
	if err := os.RemoveAll(filepath.Join(root, "deployments", "site", "tenants", "bad", "scripts")); err != nil {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer

	err := run(
		context.Background(),
		[]string{"scripts", "validate", "-repository", root, "-deployments", testDeployments},
		&stdout,
		&stderr,
	)
	if err == nil || err.Error() != "validate failed for 1 of 2 tenants" {
		t.Fatalf("run(validate) error = %v", err)
	}
	if !strings.Contains(stderr.String(), "validate failed for site/bad: inspect scripts root") {
		t.Fatalf("stderr = %q", stderr.String())
	}
	if !strings.Contains(stdout.String(), "validate: site/good\nValid bundle: 1 script, ") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRun_ValidateWithoutMatchingDeploymentsSucceeds(t *testing.T) {
	root := writeTestRepository(t, nil)
	var stdout bytes.Buffer
	if err := run(
		context.Background(),
		[]string{"scripts", "validate", "-repository", root, "-deployments", testDeployments},
		&stdout,
		&bytes.Buffer{},
	); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "No tenants to validate\n" {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestRun_ValidateRequiresRepositoryManifest(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	if err := os.Remove(filepath.Join(root, "maestro-repository.yaml")); err != nil {
		t.Fatal(err)
	}
	err := run(
		context.Background(),
		[]string{"scripts", "validate", "-repository", root, "-deployments", testDeployments},
		&bytes.Buffer{},
		&bytes.Buffer{},
	)
	if err == nil || !strings.Contains(err.Error(), "inspect repository manifest") {
		t.Fatalf("run(validate) error = %v, want missing repository manifest", err)
	}
}

func TestRun_RejectsUnknownAndExtraCommands(t *testing.T) {
	tests := [][]string{
		nil,
		{"unknown"},
		{"scripts"},
		{"scripts", "init"},
		{"scripts", "validate", "-deployments", testDeployments, "extra"},
		{"scripts", "validate"},
	}
	for _, args := range tests {
		err := run(context.Background(), args, &bytes.Buffer{}, &bytes.Buffer{})
		if err == nil {
			t.Fatalf("run(%v) error = nil, want error", args)
		}
	}
}

func TestRun_HonorsCanceledContext(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stderr bytes.Buffer
	err := run(
		ctx,
		[]string{"scripts", "validate", "-repository", root, "-deployments", testDeployments},
		&bytes.Buffer{},
		&stderr,
	)
	if err == nil || !strings.Contains(stderr.String(), "validate failed for site/edge: context canceled") {
		t.Fatalf("run(validate) error = %v, stderr = %q, want context.Canceled", err, stderr.String())
	}
}

const testDeployments = "deployments/*/deployment.yaml"

func teleportDeployment(app string) string {
	return "schema_version: 1\nauthentication: teleport\nteleport_app: " + app + "\n"
}

func remoteDeployment(authentication, server, scope string) string {
	return "schema_version: 1\nauthentication: " + authentication + "\nmaestro_url: " + server + "\nmaestro_api_scope: " + scope + "\n"
}

// writeTestRepository writes a repository with the given deployment.yaml
// contents by deployment name, and one script in each "deployment/tenant".
func writeTestRepository(t *testing.T, deployments map[string]string, tenants ...string) string {
	t.Helper()
	files := map[string]string{"maestro-repository.yaml": "schema_version: 1\n"}
	for name, config := range deployments {
		files["deployments/"+name+"/deployment.yaml"] = config
	}
	for _, name := range tenants {
		deployment, tenant, _ := strings.Cut(name, "/")
		directory := "deployments/" + deployment + "/tenants/" + tenant + "/"
		files[directory+scriptbundle.ManifestFilename] = testManifest
		files[directory+"scripts/example.star"] = testScript
	}
	return writeTestFiles(t, files)
}

func writeTestFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}
