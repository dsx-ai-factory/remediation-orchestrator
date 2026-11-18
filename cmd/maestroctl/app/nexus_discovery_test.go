// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNexusFlushCommandUsesAuthenticatedAPI(t *testing.T) {
	posts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer nexus-admin" {
			t.Error("missing deployment authentication")
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/nexus/discovery/flush" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if r.ContentLength != 0 {
			t.Errorf("flush request should have no payload, got length %d", r.ContentLength)
		}
		posts++
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintln(w, "{}")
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
		if err := run(t.Context(), []string{"nexus", "flush-discovery", "-deployment", path}, &stdout, &stderr); err != nil {
			t.Fatalf("command=%v stderr=%s", err, stderr.String())
		}
		if !strings.Contains(stdout.String(), "flush accepted") {
			t.Fatalf("output=%s", stdout.String())
		}
	}
	if posts != 2 {
		t.Fatalf("POST count=%d", posts)
	}
}

func TestNexusFlushCommandReportsUnconfirmedFlush(t *testing.T) {
	for _, lost := range []bool{false, true} {
		t.Run(fmt.Sprintf("lost-acknowledgment=%t", lost), func(t *testing.T) {
			posts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				posts++
				if lost {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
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
			if err == nil || !strings.Contains(err.Error(), "could not confirm") || (!lost && !strings.Contains(err.Error(), "503")) || stdout.Len() != 0 || posts != 1 {
				t.Fatalf("error=%v output=%s POST count=%d", err, stdout.String(), posts)
			}
		})
	}
}

func TestNexusFlushCommandValidatesArguments(t *testing.T) {
	for _, args := range [][]string{
		{"nexus", "flush-discovery"},
		{"nexus", "flush-discovery", "-deployment", "unused", "-timeout", "-1s"},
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
