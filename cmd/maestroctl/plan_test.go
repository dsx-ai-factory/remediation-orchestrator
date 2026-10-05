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
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/version"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
)

func TestRunPlanGetsOneTokenPerDeployment(t *testing.T) {
	tokenRequests := atomic.Int64{}
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenRequests.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse token request: %v", err)
		}
		if r.PostForm.Get("grant_type") != "client_credentials" ||
			r.PostForm.Get("client_id") != "script-manager" ||
			r.PostForm.Get("client_secret") != "secret" {
			t.Errorf("token request form = %v", r.PostForm)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "token-for-" + r.PostForm.Get("scope"),
			"token_type":   "Bearer",
			"expires_in":   3600,
		})
	}))
	t.Cleanup(tokenServer.Close)
	t.Setenv("MAESTRO_TOKEN_URL", tokenServer.URL)
	t.Setenv("MAESTRO_SCRIPT_MANAGER_CLIENT_ID", "script-manager")
	t.Setenv("MAESTRO_SCRIPT_MANAGER_CLIENT_SECRET", "secret")
	// Client credentials win over a personal token.
	t.Setenv("MAESTRO_TOKEN", "personal-token")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/tenant/"), "/bundle/plan")
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/tenant/"+tenantID+"/bundle/plan" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if userAgent := r.Header.Get("User-Agent"); userAgent != "maestroctl/"+version.Version {
			t.Errorf("User-Agent = %q", userAgent)
		}
		authorization, nvproxyToken := r.Header.Get("Authorization"), r.Header.Get(nvproxyAuthTokenHeader)
		switch tenantID {
		case "one", "two":
			if authorization != "Bearer token-for-api://site-a/.default" || nvproxyToken != "" {
				t.Errorf("%s authentication = %q, %q", tenantID, authorization, nvproxyToken)
			}
		case "three":
			if authorization != "" || nvproxyToken != "token-for-api://site-b/.default" {
				t.Errorf("%s authentication = %q, %q", tenantID, authorization, nvproxyToken)
			}
		}
		var payload scriptbundle.ScriptBundlePayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if len(payload.Files) != 1 || payload.Files[0].Path != "scripts/example.star" {
			t.Errorf("payload files = %+v", payload.Files)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(scriptbundleplan.Plan{Valid: true, TenantID: tenantID, BaseGeneration: 4, Create: []string{"example.star"}})
	}))
	t.Cleanup(server.Close)

	root := writeTestRepository(t, map[string]string{
		"site-a": remoteDeployment("bearer", server.URL, "api://site-a/.default"),
		"site-b": remoteDeployment("nvproxy", server.URL, "api://site-b/.default"),
	}, "site-a/one", "site-a/two", "site-b/three")
	results := filepath.Join(t.TempDir(), "results")
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	err := run(
		t.Context(),
		[]string{"scripts", "plan", "-repository", root, "-deployments", testDeployments, "-results", results},
		&stdout,
		&stderr,
	)
	if err != nil {
		t.Fatalf("run(plan) error = %v, stderr = %q", err, stderr.String())
	}
	if tokenRequests.Load() != 2 {
		t.Fatalf("token requests = %d, want one per deployment", tokenRequests.Load())
	}
	if !strings.Contains(stdout.String(), "plan: site-a/two\nPlan for tenant two at generation 4\n") {
		t.Fatalf("plan output = %q", stdout.String())
	}
	contents, err := os.ReadFile(filepath.Join(results, "site-b", "three", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got scriptbundleplan.Plan
	if err = json.Unmarshal(contents, &got); err != nil {
		t.Fatalf("decode plan.json %q: %v", contents, err)
	}
	if got.TenantID != "three" || got.BaseGeneration != 4 || len(got.Create) != 1 {
		t.Fatalf("plan.json = %+v", got)
	}
}

func TestRunPlanRequiresCredentials(t *testing.T) {
	t.Setenv("MAESTRO_TOKEN_URL", "")
	t.Setenv("MAESTRO_TOKEN", "")
	root := writeTestRepository(t, map[string]string{
		"site": remoteDeployment("bearer", "https://maestro.example", "api://site/.default"),
	}, "site/edge")
	var stderr bytes.Buffer
	err := run(t.Context(), []string{"scripts", "plan", "-repository", root, "-deployments", testDeployments}, &bytes.Buffer{}, &stderr)
	if err == nil || !strings.Contains(stderr.String(), "plan failed for site/edge: MAESTRO_TOKEN_URL, MAESTRO_SCRIPT_MANAGER_CLIENT_ID, and MAESTRO_SCRIPT_MANAGER_CLIENT_SECRET, or MAESTRO_TOKEN for one deployment, are required") {
		t.Fatalf("run(plan) error = %v, stderr = %q", err, stderr.String())
	}
}

func TestRunPlanUsesPersonalTokenForOneDeployment(t *testing.T) {
	for _, test := range []struct {
		authentication    string
		wantAuthorization string
		wantNvproxyToken  string
	}{
		{authentication: "bearer", wantAuthorization: "Bearer personal-token"},
		{authentication: "nvproxy", wantNvproxyToken: "personal-token"},
	} {
		t.Run(test.authentication, func(t *testing.T) {
			t.Setenv("MAESTRO_TOKEN_URL", "")
			t.Setenv("MAESTRO_TOKEN", "personal-token")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				authorization, nvproxyToken := r.Header.Get("Authorization"), r.Header.Get(nvproxyAuthTokenHeader)
				tunneled := strings.HasPrefix(r.URL.Path, "/api/v1/tenant/tunneled/")
				if tunneled && (authorization != "" || nvproxyToken != "") ||
					!tunneled && (authorization != test.wantAuthorization || nvproxyToken != test.wantNvproxyToken) {
					t.Errorf("%s authentication = %q, %q", r.URL.Path, authorization, nvproxyToken)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(scriptbundleplan.Plan{Valid: true})
			}))
			t.Cleanup(server.Close)

			// A Teleport deployment does not count toward the single deployment.
			root := writeTestRepository(t, map[string]string{
				"site-a": remoteDeployment(test.authentication, server.URL, "api://site-a/.default"),
				"site-b": teleportDeployment("maestro-b"),
			}, "site-a/edge", "site-b/tunneled")
			var stderr bytes.Buffer
			err := run(t.Context(), []string{
				"scripts", "plan", "-repository", root, "-deployments", testDeployments,
				"-tunnel", "maestro-b=" + strings.TrimPrefix(server.URL, "http://"),
			}, &bytes.Buffer{}, &stderr)
			if err != nil {
				t.Fatalf("run(plan) error = %v, stderr = %q", err, stderr.String())
			}
		})
	}
}

func TestRunPlanRejectsPersonalTokenForSeveralDeployments(t *testing.T) {
	t.Setenv("MAESTRO_TOKEN_URL", "")
	t.Setenv("MAESTRO_TOKEN", "personal-token")
	root := writeTestRepository(t, map[string]string{
		"site-a": remoteDeployment("bearer", "https://maestro-a.example", "api://site-a/.default"),
		"site-b": remoteDeployment("nvproxy", "https://maestro-b.example", "api://site-b/.default"),
	}, "site-a/edge", "site-b/edge")
	err := run(t.Context(), []string{"scripts", "plan", "-repository", root, "-deployments", testDeployments}, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || err.Error() != "MAESTRO_TOKEN fits one deployment; -deployments matched 2 bearer or nvproxy deployments" {
		t.Fatalf("run(plan) error = %v", err)
	}
}

func TestRunPlanUsesTeleportTunnels(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if authorization, nvproxyToken := r.Header.Get("Authorization"), r.Header.Get(nvproxyAuthTokenHeader); authorization != "" || nvproxyToken != "" {
			t.Errorf("authentication = %q, %q", authorization, nvproxyToken)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(scriptbundleplan.Plan{Valid: true, TenantID: "edge"})
	}))
	t.Cleanup(server.Close)

	root := writeTestRepository(t, map[string]string{
		"site-a": teleportDeployment("maestro-a"),
		"site-b": teleportDeployment("maestro-b"),
	}, "site-a/edge", "site-b/edge")
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	err := run(t.Context(), []string{
		"scripts", "plan", "-repository", root, "-deployments", testDeployments,
		"-tunnel", "maestro-a=" + strings.TrimPrefix(server.URL, "http://"),
	}, &stdout, &stderr)
	if err == nil || err.Error() != "plan failed for 1 of 2 tenants" {
		t.Fatalf("run(plan) error = %v", err)
	}
	if !strings.Contains(stdout.String(), "plan: site-a/edge\nPlan for tenant edge") {
		t.Fatalf("plan output = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), `plan failed for site-b/edge: no -tunnel for Teleport app "maestro-b"`) {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunPlanRejectsInvalidTunnels(t *testing.T) {
	for _, test := range []struct {
		tunnels []string
		want    string
	}{
		{[]string{"-tunnel", "maestro-a"}, "tunnel must be APP=ADDRESS"},
		{[]string{"-tunnel", "maestro-a=127.0.0.1:1", "-tunnel", "maestro-a=127.0.0.1:2"}, `duplicate tunnel for Teleport app "maestro-a"`},
	} {
		args := append([]string{"scripts", "plan", "-deployments", testDeployments}, test.tunnels...)
		if err := run(t.Context(), args, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("run(%v) error = %v, want %q", args, err, test.want)
		}
	}
}

func TestPlanEndpointEscapesTenantID(t *testing.T) {
	got, err := planEndpoint("https://maestro.example/base/", "edge/west")
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://maestro.example/base/api/v1/tenant/edge%2Fwest/bundle/plan" {
		t.Fatalf("endpoint = %q", got)
	}
}

func TestPlanEndpointRejectsCleartextRemoteServer(t *testing.T) {
	_, err := planEndpoint("http://maestro.example", "edge")
	if err == nil || !strings.Contains(err.Error(), "must use HTTPS") {
		t.Fatalf("planEndpoint error = %v, want HTTPS requirement", err)
	}
}

func TestBundleHTTPClientHasTimeoutAndRejectsRedirect(t *testing.T) {
	destinationReached := atomic.Bool{}
	destination := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		destinationReached.Store(true)
	}))
	t.Cleanup(destination.Close)
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	t.Cleanup(source.Close)

	client := newBundleHTTPClient()
	client.Transport = source.Client().Transport
	if client.Timeout != bundleRequestTimeout {
		t.Fatalf("client timeout = %s, want %s", client.Timeout, bundleRequestTimeout)
	}
	_, err := requestBundlePlan(t.Context(), client, source.URL, bundleRequestAuth{}, []byte("{}"))
	if !errors.Is(err, errBundlePlanRedirect) {
		t.Fatalf("requestBundlePlan() error = %v, want redirect rejection", err)
	}
	if destinationReached.Load() {
		t.Fatal("redirect destination received the Bundle request")
	}
}

func TestRequestBundlePlanReturnsServerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_bundle","message":"bundle is invalid"}}`))
	}))
	t.Cleanup(server.Close)

	_, err := requestBundlePlan(t.Context(), server.Client(), server.URL, bundleRequestAuth{}, []byte("{}"))
	if err == nil || !strings.Contains(err.Error(), "bundle is invalid") {
		t.Fatalf("requestBundlePlan error = %v", err)
	}
}
