// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
)

func TestSyncAuthConfigValidation(t *testing.T) {
	for _, syncEnabled := range []bool{false, true} {
		for _, authEnabled := range []bool{false, true} {
			for _, tenantID := range []string{"", "example.onmicrosoft.com", " "} {
				t.Run(fmt.Sprintf("sync=%t/auth=%t/tenant=%q", syncEnabled, authEnabled, tenantID), func(t *testing.T) {
					cfg := ModuleConfig{
						SyncNodeHealthHistoryEnabled:           syncEnabled,
						SyncNodeHealthHistoryTokenAuthEnabled:  authEnabled,
						SyncNodeHealthHistoryBaseURL:           "https://maestro.example.com",
						SyncNodeHealthHistoryAppScope:          "api://example/.default",
						SyncNodeHealthHistoryEntraClientID:     "example-client",
						SyncNodeHealthHistoryEntraClientSecret: "example-secret",
					}
					if err := json.Unmarshal([]byte(fmt.Sprintf(`{"sync_node_health_history_entra_tenant_id":%q}`, tenantID)), &cfg); err != nil {
						t.Fatal(err)
					}
					// Recorded pre-tenant configs must remain loadable during replay.
					if err := cfg.Validate(); err != nil {
						t.Fatalf("Validate() = %v, want nil", err)
					}
				})
			}
		}
	}
}

func TestSyncAuthConfigSerialization(t *testing.T) {
	for _, tenantID := range []string{"", "example.onmicrosoft.com"} {
		t.Run(tenantID, func(t *testing.T) {
			payload := json.RawMessage(fmt.Sprintf(`{"sync_node_health_history_entra_tenant_id":%q}`, tenantID))
			parsed, err := modules.ParseModuleInput(ModuleName, payload)
			if err != nil {
				t.Fatal(err)
			}
			cfg := parsed.(*ModuleConfig)
			cfg.applyRuntimeDefaults()
			encoded, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			var values map[string]any
			if jsonErr := json.Unmarshal(encoded, &values); jsonErr != nil {
				t.Fatal(jsonErr)
			}
			if tenantID == "" {
				if value, ok := values["sync_node_health_history_entra_tenant_id"]; ok && value != "" {
					t.Fatalf("empty tenant default = %v", value)
				}
			} else if values["sync_node_health_history_entra_tenant_id"] != tenantID {
				t.Fatalf("JSON tenant = %v, want %q", values["sync_node_health_history_entra_tenant_id"], tenantID)
			}
			tomlBytes, err := toml.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			var tomlValues map[string]any
			if _, decodeErr := toml.Decode(string(tomlBytes), &tomlValues); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			if tomlValues["sync_node_health_history_entra_tenant_id"] != tenantID {
				t.Fatalf("TOML tenant = %v, want %q", tomlValues["sync_node_health_history_entra_tenant_id"], tenantID)
			}
			var roundtrip ModuleConfig
			if _, decodeErr := toml.Decode(string(tomlBytes), &roundtrip); decodeErr != nil {
				t.Fatal(decodeErr)
			}
			back, err := json.Marshal(roundtrip)
			if err != nil {
				t.Fatal(err)
			}
			if string(back) != string(encoded) {
				t.Fatalf("TOML roundtrip changed config: got %s, want %s", back, encoded)
			}
		})
	}
}

func TestSyncAuthConfigDescriptor(t *testing.T) {
	desc, ok := modules.GetModuleConfigDescriptor(ModuleName)
	if !ok {
		t.Fatal("missing screentest config descriptor")
	}
	foundSyncEnabled := false
	for _, group := range desc.FieldGroups {
		for _, row := range group.Rows {
			for _, field := range row.Fields {
				switch field.JSONPath {
				case "sync_node_health_history_enabled":
					foundSyncEnabled = true
				case "sync_node_health_history_token_auth_enabled", "sync_node_health_history_entra_tenant_id", "sync_node_health_history_entra_client_id", "sync_node_health_history_entra_client_secret", "sync_node_health_history_app_scope":
					t.Errorf("authentication setting %q must remain full-config-only", field.JSONPath)
				}
			}
		}
	}
	if !foundSyncEnabled {
		t.Fatal("missing sync enablement field")
	}
}

func TestSyncAuthClientTransport(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tenantID    string
		authEnabled bool
	}{
		{name: "missing", authEnabled: true},
		{name: "blank", tenantID: " \t\n", authEnabled: true},
		{name: "Unicode blank", tenantID: "\u00a0\u2003", authEnabled: true},
		{name: "configured", tenantID: "example.onmicrosoft.com", authEnabled: true},
		{name: "nonblank raw value", tenantID: " example.onmicrosoft.com ", authEnabled: true},
		{name: "disabled missing"},
		{name: "disabled blank", tenantID: " \t\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ModuleConfig{
				SyncNodeHealthHistoryTokenAuthEnabled:  tc.authEnabled,
				SyncNodeHealthHistoryEntraTenantID:     tc.tenantID,
				SyncNodeHealthHistoryEntraClientID:     "example-client-id",
				SyncNodeHealthHistoryEntraClientSecret: "example-client-secret",
				SyncNodeHealthHistoryAppScope:          "api://example/.default",
			}
			client := newSyncClient(&cfg)
			if tc.authEnabled {
				transport, ok := client.Transport.(*authRoundTripper)
				if !ok || transport.tenantID != tc.tenantID {
					t.Fatal("authentication transport did not retain the configured tenant verbatim")
				}
			} else if client.Transport != nil {
				t.Fatal("disabled authentication installed a transport")
			}
		})
	}
}

func TestSyncAuthConfiguredTenantAndCache(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tenantID    string
		validity    time.Duration
		wantRefresh bool
		authEnabled bool
	}{
		{"cached", "invalid/tenant", time.Hour, false, true},
		{"refresh before expiry", "invalid/tenant", 30 * time.Second, true, true},
		{"expired", "invalid/tenant", -time.Hour, true, true},
		{"authentication disabled", "invalid/tenant", 0, false, false},
		{"nonblank tenant is not trimmed", " example.onmicrosoft.com ", 0, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cfg ModuleConfig
			// Invalid SDK tenant syntax makes credential construction fail before
			// network access; a canceled context also bounds the old tenant path.
			if err := json.Unmarshal([]byte(`{
                "sync_node_health_history_token_auth_enabled":true,
                "sync_node_health_history_entra_tenant_id":"invalid/tenant",
                "sync_node_health_history_entra_client_id":"example-client",
                "sync_node_health_history_entra_client_secret":"example-secret",
                "sync_node_health_history_app_scope":"api://example/.default"
            }`), &cfg); err != nil {
				t.Fatal(err)
			}
			cfg.SyncNodeHealthHistoryTokenAuthEnabled = tc.authEnabled
			cfg.SyncNodeHealthHistoryEntraTenantID = tc.tenantID
			requests := make(chan http.Header, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- r.Header.Clone()
				w.WriteHeader(http.StatusNoContent)
			}))
			defer srv.Close()
			client := newSyncClient(&cfg)
			if client.Timeout != 30*time.Second {
				t.Fatalf("HTTP timeout = %s, want 30s", client.Timeout)
			}
			if tc.authEnabled {
				art := client.Transport.(*authRoundTripper)
				art.token = "cached-token"
				art.expiresAt = time.Now().Add(tc.validity)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.wantRefresh {
				cancel()
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if tc.wantRefresh {
				if err == nil || !strings.Contains(err.Error(), "failed to create credential: invalid tenantID") {
					t.Fatalf("Do() = %v, want configured tenant rejected by credential constructor", err)
				}
				select {
				case <-requests:
					t.Fatal("sent request after credential error")
				default:
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				t.Fatalf("request status = %d, want 204", resp.StatusCode)
			}
			// Compare outbound protocol bytes, not inbound identity claims.
			wantHeaders := http.Header{"X-Nvproxy-Auth-Token": nil}
			if tc.authEnabled {
				wantHeaders["X-Nvproxy-Auth-Token"] = []string{"cached-token"}
			}
			select {
			case gotHeaders := <-requests:
				for name, want := range wantHeaders {
					if got := gotHeaders[name]; !slices.Equal(got, want) {
						t.Errorf("outgoing header %s = %v, want %v", name, got, want)
					}
				}
			default:
				t.Fatal("server did not receive the request")
			}
		})
	}
}

func TestSyncAuthMissingTenantFailsBeforeCacheAndRequest(t *testing.T) {
	for _, tenantID := range []string{"", " \t\n", "\u00a0\u2003"} {
		for _, cache := range []struct {
			name    string
			token   string
			expires time.Time
		}{
			{name: "empty"},
			{name: "expired", token: "cached-token", expires: time.Now().Add(-time.Hour)},
			{name: "valid", token: "cached-token", expires: time.Now().Add(time.Hour)},
		} {
			t.Run(fmt.Sprintf("tenant=%q/cache=%s", tenantID, cache.name), func(t *testing.T) {
				requests := make(chan http.Header, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests <- r.Header.Clone()
					w.WriteHeader(http.StatusNoContent)
				}))
				defer server.Close()
				art := &authRoundTripper{rt: http.DefaultTransport, tenantID: tenantID, token: cache.token, expiresAt: cache.expires}
				request, err := http.NewRequest(http.MethodGet, server.URL, nil)
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("X-Example", "preserved")
				response, err := art.RoundTrip(request)
				if response != nil {
					response.Body.Close()
				}
				const want = "sync_node_health_history_entra_tenant_id is required for authenticated requests"
				if err == nil || err.Error() != want {
					t.Fatalf("RoundTrip() error = %v, want %q", err, want)
				}
				if !reflect.DeepEqual(request.Header, http.Header{"X-Example": {"preserved"}}) {
					t.Fatalf("request headers changed: %v", request.Header)
				}
				if art.token != cache.token || !art.expiresAt.Equal(cache.expires) {
					t.Fatal("cached token changed before rejecting missing tenant")
				}
				select {
				case <-requests:
					t.Fatal("missing tenant reached downstream transport")
				default:
				}
			})
		}
	}
}
