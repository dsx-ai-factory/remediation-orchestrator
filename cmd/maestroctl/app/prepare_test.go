// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundleapi"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundlerelease"
)

func TestPrepareStagesNamedManifestsWithTheirDeployments(t *testing.T) {
	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-b": teleportDeployment("maestro-b"),
	}, "site-a/one", "site-a/two", "site-b/three")
	var stdout, stderr bytes.Buffer
	if err := run(t.Context(), []string{
		"scripts", "prepare", "-repository", root, "-deployments", testDeployments,
		"deployments/site-a/tenants/two/maestro.yaml", "deployments/site-a/tenants/one/maestro.yaml",
	}, &stdout, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	if stdout.String() != "Prepared 2 tenant bundle(s) in .prepared-bundles/\n" {
		t.Fatalf("unexpected output %q", stdout.String())
	}
	prepared := filepath.Join(root, ".prepared-bundles")
	for _, name := range []string{"maestro-repository.yaml", "deployments/site-a/deployment.yaml", "deployments/site-a/tenants/one/maestro.yaml", "deployments/site-a/tenants/two/scripts/example.star"} {
		if _, err := os.Stat(filepath.Join(prepared, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(prepared, "deployments", "site-b")); !os.IsNotExist(err) {
		t.Fatalf("deployment without selected tenants was prepared: %v", err)
	}
}

func TestPrepareRejectsManifestOutsideMatchedDeployments(t *testing.T) {
	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-b": teleportDeployment("maestro-b"),
	}, "site-a/one", "site-b/two")
	err := run(t.Context(), []string{
		"scripts", "prepare", "-repository", root, "-deployments", "deployments/site-a/deployment.yaml",
		"deployments/site-b/tenants/two/maestro.yaml",
	}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "is not a tenant of a deployment that -deployments matches") {
		t.Fatalf("run(prepare) error = %v", err)
	}
}

func TestScriptExclusionsFromPrepareThroughDeploy(t *testing.T) {
	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	manifest := "deployments/site/tenants/edge/maestro.yaml"
	if err := os.WriteFile(filepath.Join(root, manifest), []byte("schema_version: 1\nscripts:\n  exclude: ['**/__tests__/**']\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testFile := "deployments/site/tenants/edge/scripts/plans/__tests__/workflow_test.star"
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, testFile)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, testFile), []byte("invalid syntax !\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"scripts", "prepare", "-repository", root, "-deployments", testDeployments, manifest}, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	prepared := filepath.Join(root, ".prepared-bundles")
	if _, err := os.Stat(filepath.Join(prepared, testFile)); err != nil {
		t.Fatalf("prepare removed test sources: %v", err)
	}
	results := filepath.Join(t.TempDir(), "results")
	var stdout bytes.Buffer
	if err := run(t.Context(), []string{"scripts", "validate", "-repository", prepared, "-deployments", testDeployments, "-results", results}, &stdout, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Valid bundle: 1 script,") {
		t.Fatalf("validate output = %q", stdout.String())
	}

	var plans, deployments atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if bytes.Contains(body, []byte(`"exclude"`)) {
			t.Errorf("upload contains client-only exclusions: %s", body)
		}
		var payload scriptbundle.ScriptBundlePayload
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&payload); err != nil {
			t.Error(err)
		}
		if len(payload.Files) != 1 || payload.Files[0].Path != "scripts/example.star" {
			t.Errorf("upload contains unexpected sources: %+v", payload.Files)
		}
		if _, err := scriptbundle.Validate(r.Context(), payload); err != nil {
			t.Errorf("uploaded bundle is invalid: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tenant/edge/bundle/plan":
			plans.Add(1)
			_ = json.NewEncoder(w).Encode(scriptbundleplan.Plan{Valid: true, TenantID: "edge", BaseGeneration: 4})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/tenant/edge/bundle":
			deployments.Add(1)
			_ = json.NewEncoder(w).Encode(scriptbundleapi.DeploymentResponse{Outcome: scriptbundlerelease.OutcomeActivated, TenantID: "edge", Generation: 5})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	for _, command := range []string{"plan", "deploy"} {
		args := []string{"scripts", command, "-repository", prepared, "-deployments", testDeployments, "-results", results, "-tunnel", "maestro-site=" + strings.TrimPrefix(server.URL, "http://")}
		if err := run(t.Context(), args, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
			t.Fatalf("%s: %v", command, err)
		}
	}
	if plans.Load() != 2 || deployments.Load() != 1 {
		t.Fatalf("received %d plans and %d deployments", plans.Load(), deployments.Load())
	}
}
