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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleapi"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
)

func TestRunDeployPlansThenPutsSameBundle(t *testing.T) {
	var plannedBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/tenant/edge/bundle/plan":
			plannedBody = readRequestBody(t, r)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(scriptbundleplan.Plan{Valid: true, TenantID: "edge", BaseGeneration: 4})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/tenant/edge/bundle":
			if r.Header.Get("If-Match") != scriptbundleapi.GenerationETag(4) {
				t.Errorf("If-Match = %q", r.Header.Get("If-Match"))
			}
			if got := readRequestBody(t, r); !bytes.Equal(got, plannedBody) {
				t.Errorf("deploy body differs from planned body")
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(scriptbundleapi.DeploymentResponse{
				Outcome:    scriptbundlerelease.OutcomeActivated,
				TenantID:   "edge",
				Generation: 5,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	results := filepath.Join(t.TempDir(), "results")
	var stdout bytes.Buffer
	err := run(t.Context(), deployArgs(root, server, "-results", results), &stdout, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Plan for tenant edge at generation 4\n") ||
		!strings.Contains(stdout.String(), "Bundle activated for tenant edge at generation 5\n") {
		t.Fatalf("output = %q", stdout.String())
	}
	for _, name := range []string{"plan.json", "deploy.json"} {
		if _, err := os.Stat(filepath.Join(results, "site", "edge", name)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRunDeployStopsWhenPlanIsInvalid(t *testing.T) {
	putCount := atomic.Int64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			putCount.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(scriptbundleplan.Plan{Valid: false})
	}))
	t.Cleanup(server.Close)

	root := writeTestRepository(t, map[string]string{"site": teleportDeployment("maestro-site")}, "site/edge")
	var stderr bytes.Buffer
	err := run(t.Context(), deployArgs(root, server), &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(stderr.String(), "deploy failed for site/edge: bundle is not valid") {
		t.Fatalf("run(deploy) error = %v, stderr = %q", err, stderr.String())
	}
	if putCount.Load() != 0 {
		t.Fatalf("PUT count = %d", putCount.Load())
	}
}

func deployArgs(root string, server *httptest.Server, extra ...string) []string {
	return append([]string{
		"scripts", "deploy", "-repository", root, "-deployments", testDeployments,
		"-tunnel", "maestro-site=" + strings.TrimPrefix(server.URL, "http://"),
	}, extra...)
}

func readRequestBody(t *testing.T, r *http.Request) []byte {
	t.Helper()
	var payload scriptbundle.ScriptBundlePayload
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
