// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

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
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

func nexusTestServer(t *testing.T) (*httptest.Server, nexuslifecycle.Store) {
	t.Helper()
	store := nexuslifecycle.Store{Pool: dbtest.NewMaestroTestDB(t)}
	mux := http.NewServeMux()
	nexuslifecycle.NewServer(slogt.New(t), store).RegisterRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewRBACAuthorizer("site-admins")))
	server := nexusCommandServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var claims *token.Claims
		switch r.Header.Get("Authorization") {
		case "Bearer nexus-admin":
			claims = &token.Claims{Email: "admin@example.com", Groups: []string{"site-admins"}}
		case "Bearer nexus-viewer":
			claims = &token.Claims{Email: "viewer@example.com", Groups: []string{"viewers"}}
		}
		if claims != nil {
			r = r.WithContext(token.ContextWithClaims(r.Context(), claims))
		}
		mux.ServeHTTP(w, r)
	}))
	return server, store
}

func nexusCommandServer(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	t.Setenv("MAESTRO_TOKEN_URL", "")
	t.Setenv("MAESTRO_SCRIPT_MANAGER_CLIENT_ID", "")
	t.Setenv("MAESTRO_TOKEN", "nexus-admin")
	t.Setenv("MAESTRO_NVPROXY_TOKEN", "")
	// The command must never try to use this credential.
	t.Setenv("MAESTRO_DB_CONNECTION_STRING", "must-not-be-used")
	return server
}

func nexusArgs(t *testing.T, server *httptest.Server, manifest string, extra ...string) []string {
	t.Helper()
	deployment := filepath.Join(filepath.Dir(manifest), "deployment.yaml")
	if err := os.WriteFile(deployment, []byte(remoteDeployment("bearer", server.URL, "api://nexus/.default")), 0o600); err != nil {
		t.Fatal(err)
	}
	return append([]string{"nexus", "-deployment", deployment, "-manifest", manifest}, extra...)
}

func TestNexusCommandPlansAndRequiresAcceptance(t *testing.T) {
	server, _ := nexusTestServer(t)
	path := filepath.Join(t.TempDir(), "nexus.toml")
	initial := "revision=1\ndescription=\"initial\"\n[[services]]\nendpoint=\"inventory\"\nname=\"hardware\"\n"
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run(t.Context(), nexusArgs(t, server, path, "-apply"), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("revision=2\ndescription=\"retire\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if err := run(t.Context(), nexusArgs(t, server, path), &stdout, &stderr); err == nil {
		t.Fatal("removal plan did not fail")
	}
	var p nexuslifecycle.Plan
	if err := json.Unmarshal(stdout.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Acceptance == "" || len(p.Removals) != 1 {
		t.Fatalf("plan=%+v", p)
	}
	stdout.Reset()
	if err := run(t.Context(), nexusArgs(t, server, path, "-apply"), &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "removal_acceptance_required") {
		t.Fatalf("unaccepted apply=%v", err)
	}
	var rejected nexuslifecycle.Plan
	if err := json.Unmarshal(stdout.Bytes(), &rejected); err != nil || rejected.Acceptance != p.Acceptance {
		t.Fatalf("unaccepted apply lost report: %s %v", stdout.String(), err)
	}
	if err := run(t.Context(), nexusArgs(t, server, path, "-apply", "-accept-removals", p.Acceptance, "-wait", "5s"), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), nexusArgs(t, server, path, "-wait", "1s"), &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "-wait requires") {
		t.Fatalf("invalid wait=%v", err)
	}
}

func TestNexusCommandWaitKeepsPendingRetirements(t *testing.T) {
	var completed atomic.Bool
	var reads atomic.Int32
	server := nexusCommandServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/nexus/catalog/plan":
			_ = json.NewEncoder(w).Encode(nexuslifecycle.Plan{Revision: 2, Acceptance: "approved"})
		case "PUT /api/v1/nexus/catalog":
			var request nexuslifecycle.ApplyRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Catalog.Revision != 2 || request.Acceptance != "approved" {
				t.Errorf("apply=%+v error=%v", request, err)
			}
			_ = json.NewEncoder(w).Encode(nexuslifecycle.Plan{Revision: 2})
		case "GET /api/v1/nexus/retirements/2":
			reads.Add(1)
			var outstanding int64
			if !completed.Load() {
				outstanding = 1
			}
			_ = json.NewEncoder(w).Encode(nexuslifecycle.RetirementStatus{Outstanding: outstanding})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	path := filepath.Join(t.TempDir(), "nexus.toml")
	if err := os.WriteFile(path, []byte("revision=2\ndescription=\"retire\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := nexusArgs(t, server, path, "-apply", "-accept-removals", "approved", "-wait", "200ms")
	if err := run(t.Context(), args, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "retirement is incomplete") {
		t.Fatalf("pending retirement wait=%v", err)
	}
	completed.Store(true)
	args[len(args)-1] = "5s"
	if err := run(t.Context(), args, &stdout, &stderr); err != nil {
		t.Fatalf("resume wait after reconciliation=%v", err)
	}
	if reads.Load() < 2 {
		t.Fatal("command did not poll both pending and completed retirement")
	}
}

func TestNexusCommandRejectsUnauthorizedAPIRequests(t *testing.T) {
	server := nexusCommandServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := http.StatusUnauthorized
		if r.Header.Get("Authorization") == "Bearer nexus-viewer" {
			status = http.StatusForbidden
		}
		http.Error(w, "access denied", status)
	}))
	path := filepath.Join(t.TempDir(), "nexus.toml")
	if err := os.WriteFile(path, []byte("revision=1\ndescription=\"initial\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ token, status string }{
		{"invalid-token", "401 Unauthorized"},
		{"nexus-viewer", "403 Forbidden"},
	} {
		t.Setenv("MAESTRO_TOKEN", test.token)
		var output bytes.Buffer
		err := run(t.Context(), nexusArgs(t, server, path, "-apply"), &output, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), test.status) || output.Len() != 0 {
			t.Fatalf("token=%s error=%v output=%s", test.token, err, output.String())
		}
	}
}

func TestNexusCommandUsesDeploymentAuthentication(t *testing.T) {
	for _, mode := range []string{"bearer", "nvproxy", "teleport"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("MAESTRO_TOKEN_URL", "")
			t.Setenv("MAESTRO_SCRIPT_MANAGER_CLIENT_ID", "")
			t.Setenv("MAESTRO_TOKEN", "access-token")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wantBearer, wantProxy := "", ""
				switch mode {
				case "bearer":
					wantBearer = "Bearer access-token"
				case "nvproxy":
					wantProxy = "access-token"
				}
				if r.Header.Get("Authorization") != wantBearer || r.Header.Get(nvproxyAuthTokenHeader) != wantProxy {
					t.Errorf("incorrect %s authentication headers", mode)
				}
				if r.URL.Path != "/api/v1/nexus/catalog/plan" || r.Method != http.MethodPost {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
				var catalog nexuslifecycle.Catalog
				if err := json.NewDecoder(r.Body).Decode(&catalog); err != nil || catalog.Revision != 1 {
					t.Errorf("catalog=%+v error=%v", catalog, err)
				}
				_ = json.NewEncoder(w).Encode(nexuslifecycle.Plan{Revision: 1})
			}))
			t.Cleanup(server.Close)
			dir := t.TempDir()
			manifest := filepath.Join(dir, "nexus.toml")
			deployment := filepath.Join(dir, "deployment.yaml")
			cfg := remoteDeployment(mode, server.URL, "api://nexus/.default")
			extra := []string{}
			if mode == "teleport" {
				cfg = teleportDeployment("maestro-site")
				extra = []string{"-tunnel", "maestro-site=" + strings.TrimPrefix(server.URL, "http://")}
			}
			if err := os.WriteFile(manifest, []byte("revision=1\ndescription=\"initial\"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(deployment, []byte(cfg), 0o600); err != nil {
				t.Fatal(err)
			}
			args := append([]string{"nexus", "-manifest", manifest, "-deployment", deployment}, extra...)
			if err := run(t.Context(), args, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNexusWaitDoesNotTreatAPIFailureAsCompletion(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		err := waitForNexusRetirement(t.Context(), newAPIHTTPClient(), serverConnection{server: server.URL}, 1, time.Second, "")
		server.Close()
		if err == nil {
			t.Fatalf("HTTP %d treated as retirement completion", status)
		}
	}
}
