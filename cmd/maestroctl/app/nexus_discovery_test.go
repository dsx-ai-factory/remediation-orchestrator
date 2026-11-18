// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
)

func TestNexusFlushCommandUsesAuthenticatedAPIAndStableRequestID(t *testing.T) {
	id := uuid.NewString()
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer nexus-admin" {
			t.Error("missing deployment authentication")
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/nexus/discovery/flush" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		var request nexusdiscovery.FlushRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.RequestID != id {
			t.Errorf("request=%+v err=%v", request, err)
		}
		posts++
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(nexusdiscovery.FlushStatus{RequestID: id, Generation: 7})
	}))
	defer server.Close()
	t.Setenv("MAESTRO_TOKEN", "nexus-admin")
	t.Setenv("MAESTRO_TOKEN_URL", "")
	t.Setenv("MAESTRO_NVPROXY_TOKEN", "")
	t.Setenv("MAESTRO_DB_CONNECTION_STRING", "must-not-be-used")
	path := filepath.Join(t.TempDir(), "deployment.yaml")
	if err := os.WriteFile(path, []byte(remoteDeployment("bearer", server.URL, "api://nexus/.default")), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		var stdout, stderr bytes.Buffer
		if err := run(t.Context(), []string{"nexus", "flush-discovery", "-deployment", path, "-request-id", id}, &stdout, &stderr); err != nil {
			t.Fatalf("command=%v stderr=%s", err, stderr.String())
		}
		var result nexusdiscovery.FlushStatus
		if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Generation != 7 {
			t.Fatalf("output=%s err=%v", stdout.String(), err)
		}
	}
	if posts != 2 {
		t.Fatalf("POST count=%d", posts)
	}
}

func TestNexusFlushCommandReportsCoordinatorFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	t.Setenv("MAESTRO_TOKEN", "nexus-admin")
	t.Setenv("MAESTRO_TOKEN_URL", "")
	t.Setenv("MAESTRO_NVPROXY_TOKEN", "")
	path := filepath.Join(t.TempDir(), "deployment.yaml")
	if err := os.WriteFile(path, []byte(remoteDeployment("bearer", server.URL, "api://nexus/.default")), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	err := run(t.Context(), []string{"nexus", "flush-discovery", "-deployment", path}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("status failure=%v", err)
	}
}

func TestNexusFlushCommandValidatesArguments(t *testing.T) {
	for _, args := range [][]string{
		{"nexus", "flush-discovery"},
		{"nexus", "flush-discovery", "-deployment", "unused", "-wait", "-1s"},
		{"nexus", "flush-discovery", "-deployment", "unused", "-request-id", "bad"},
	} {
		t.Run(fmt.Sprint(args), func(t *testing.T) {
			var out, stderr bytes.Buffer
			if err := run(t.Context(), args, &out, &stderr); err == nil {
				t.Fatal("invalid command accepted")
			}
		})
	}
}
