// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package grafana

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store/mockstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
)

type failingGrafanaEntrypointStore struct {
	*mockstore.MockStore
}

func (s *failingGrafanaEntrypointStore) GetLatestEntrypoints(context.Context, scriptrt.EntrypointType) ([]*scriptrt.Entrypoint, error) {
	return nil, errors.New("entrypoint lookup failed")
}

func newGrafanaTestRuntime(t *testing.T, mod *module) *scriptrt.Runtime {
	t.Helper()

	modules := scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("grafana", scriptrt.ModuleFunc(
			mod.Doc(),
			func(s *scriptrt.Session, l *slog.Logger) scriptrt.StarDict {
				return mod.ToStarDict(s, l)
			},
			mod.StarTypes()...,
		)),
	)
	return scriptrt.NewRuntimeWithModules(slogt.New(t), modules)
}

func newGrafanaEntrypointStore(t *testing.T, tokens ...string) *mockstore.MockStore {
	t.Helper()

	var handlers strings.Builder
	var registrations strings.Builder
	for i, token := range tokens {
		handlerName := "handle_alert_" + strconv.Itoa(i)
		handlers.WriteString("def ")
		handlers.WriteString(handlerName)
		handlers.WriteString("(alert):\n    pass\n\n")

		registrations.WriteString("grafana.on_alert(")
		registrations.WriteString(strconv.Quote("handler_" + strconv.Itoa(i)))
		registrations.WriteString(", register_workflow(")
		registrations.WriteString(handlerName)
		registrations.WriteString("), ")
		registrations.WriteString(strconv.Quote(token))
		registrations.WriteString(")\n")
	}

	script := scriptrt.Script{
		Name:     "test.star",
		Contents: handlers.String() + registrations.String(),
	}
	session, err := newGrafanaTestRuntime(t, &module{}).LoadScript(&script)
	if err != nil {
		t.Fatalf("LoadScript() failed: %v", err)
	}
	entrypoints, err := session.GetEntrypoints()
	if err != nil {
		t.Fatalf("GetEntrypoints() failed: %v", err)
	}

	st := mockstore.NewMockStore(mockstore.MockStoreData{Scripts: []scriptrt.Script{script}})
	for _, entrypoint := range entrypoints {
		if err := st.AddOrUpdateEntrypoint(t.Context(), entrypoint); err != nil {
			t.Fatalf("AddOrUpdateEntrypoint() failed: %v", err)
		}
	}
	return st
}

func TestRegisterRoutesRegistersWebhook(t *testing.T) {
	cfg := &ModuleConfig{
		WebhookPath: "/webhook",
	}

	store := mockstore.NewMockStore(mockstore.MockStoreData{})
	mux := http.NewServeMux()
	mod, err := NewModule(cfg, store, "test-queue", nil)
	if err != nil {
		t.Fatalf("NewModule() failed: %v", err)
	}

	mod.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))

	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader("{"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected status %d, got %d", http.StatusUnauthorized, rec.Code)
	}
}

func TestAlertFiltering(t *testing.T) {
	tests := []struct {
		name     string
		opts     *onAlertOpts
		alert    *Alert
		expected bool
	}{
		{
			name:     "empty filters match all alerts",
			opts:     &onAlertOpts{},
			alert:    &Alert{AlertName: "DiskSpaceLow", Severity: "warning", Status: "firing", Labels: map[string]string{"env": "production"}},
			expected: true,
		},
		{
			name:     "alert_name filter matches",
			opts:     &onAlertOpts{AlertName: "DiskSpaceLow"},
			alert:    &Alert{AlertName: "DiskSpaceLow", Severity: "warning"},
			expected: true,
		},
		{
			name:     "alert_name filter does not match",
			opts:     &onAlertOpts{AlertName: "MemoryHigh"},
			alert:    &Alert{AlertName: "DiskSpaceLow", Severity: "warning"},
			expected: false,
		},
		{
			name:     "severity filter matches critical",
			opts:     &onAlertOpts{Severity: "critical"},
			alert:    &Alert{AlertName: "DiskSpaceLow", Severity: "critical"},
			expected: true,
		},
		{
			name:     "severity filter does not match",
			opts:     &onAlertOpts{Severity: "critical"},
			alert:    &Alert{AlertName: "DiskSpaceLow", Severity: "warning"},
			expected: false,
		},
		{
			name:     "status filter matches firing",
			opts:     &onAlertOpts{Status: "firing"},
			alert:    &Alert{Status: "firing"},
			expected: true,
		},
		{
			name:     "status filter does not match resolved",
			opts:     &onAlertOpts{Status: "firing"},
			alert:    &Alert{Status: "resolved"},
			expected: false,
		},
		{
			name:     "labels filter matches single label",
			opts:     &onAlertOpts{Labels: map[string]string{"env": "production"}},
			alert:    &Alert{Labels: map[string]string{"env": "production", "team": "sre"}},
			expected: true,
		},
		{
			name:     "labels filter does not match wrong value",
			opts:     &onAlertOpts{Labels: map[string]string{"env": "production"}},
			alert:    &Alert{Labels: map[string]string{"env": "staging"}},
			expected: false,
		},
		{
			name:     "labels filter does not match missing label",
			opts:     &onAlertOpts{Labels: map[string]string{"env": "production"}},
			alert:    &Alert{Labels: map[string]string{"team": "sre"}},
			expected: false,
		},
		{
			name:     "labels filter matches multiple labels",
			opts:     &onAlertOpts{Labels: map[string]string{"env": "production", "team": "sre"}},
			alert:    &Alert{Labels: map[string]string{"env": "production", "team": "sre", "app": "web"}},
			expected: true,
		},
		{
			name:     "labels filter fails when one label mismatches",
			opts:     &onAlertOpts{Labels: map[string]string{"env": "production", "team": "sre"}},
			alert:    &Alert{Labels: map[string]string{"env": "production", "team": "devops"}},
			expected: false,
		},
		{
			name:     "combined filters all match",
			opts:     &onAlertOpts{AlertName: "DiskSpaceLow", Severity: "critical", Status: "firing", Labels: map[string]string{"env": "production"}},
			alert:    &Alert{AlertName: "DiskSpaceLow", Severity: "critical", Status: "firing", Labels: map[string]string{"env": "production"}},
			expected: true,
		},
		{
			name:     "combined filters fail on one mismatch",
			opts:     &onAlertOpts{AlertName: "DiskSpaceLow", Severity: "critical", Status: "firing"},
			alert:    &Alert{AlertName: "DiskSpaceLow", Severity: "warning", Status: "firing"},
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := matchesFilter(tt.opts, tt.alert)
			if result != tt.expected {
				t.Errorf("matchesFilter() = %v, expected %v", result, tt.expected)
			}
		})
	}
}

func TestWebhookPayloadParsing(t *testing.T) {
	tests := []struct {
		name           string
		body           string
		requestToken   string
		maxPayloadSize int64
		expectedStatus int
		expectedInBody string
	}{
		{
			name:           "missing token is rejected before parsing",
			body:           `{invalid json}`,
			maxPayloadSize: DefaultMaxPayloadSize,
			expectedStatus: http.StatusUnauthorized,
			expectedInBody: "Unauthorized",
		},
		{
			name:           "wrong token is rejected before parsing",
			body:           `{invalid json}`,
			requestToken:   "wrong-token",
			maxPayloadSize: DefaultMaxPayloadSize,
			expectedStatus: http.StatusUnauthorized,
			expectedInBody: "Unauthorized",
		},
		{
			name:           "invalid json with matching token",
			body:           `{invalid json}`,
			requestToken:   "secret-token",
			maxPayloadSize: DefaultMaxPayloadSize,
			expectedStatus: http.StatusBadRequest,
			expectedInBody: "Invalid JSON",
		},
		{
			name:           "empty body",
			body:           ``,
			requestToken:   "secret-token",
			maxPayloadSize: DefaultMaxPayloadSize,
			expectedStatus: http.StatusBadRequest,
			expectedInBody: "Invalid JSON",
		},
		{
			name:           "payload too large",
			body:           `{"status":"firing","alerts":[` + strings.Repeat(`{"status":"firing"},`, 1000) + `{"status":"firing"}]}`,
			requestToken:   "secret-token",
			maxPayloadSize: 100,
			expectedStatus: http.StatusRequestEntityTooLarge,
			expectedInBody: "Payload too large",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ModuleConfig{
				WebhookPath:    "/webhook",
				MaxPayloadSize: tt.maxPayloadSize,
			}

			store := newGrafanaEntrypointStore(t, "secret-token")

			m := &module{
				store:           store,
				taskQueue:       "test-queue",
				executeWorkflow: nil,
				cfg:             cfg,
			}

			handler := newWebhookHandler(m)

			req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			if tt.requestToken != "" {
				req.Header.Set("Authorization", "Bearer "+tt.requestToken)
			}

			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code != tt.expectedStatus {
				t.Errorf("got status %d, expected %d, body: %s", rr.Code, tt.expectedStatus, rr.Body.String())
			}

			if tt.expectedInBody != "" && !strings.Contains(rr.Body.String(), tt.expectedInBody) {
				t.Errorf("response body %q does not contain %q", rr.Body.String(), tt.expectedInBody)
			}
		})
	}
}

func TestAuthenticateEntrypointsSelectsMatchingToken(t *testing.T) {
	store := newGrafanaEntrypointStore(t, "token-a", "token-b")
	handler := newWebhookHandler(&module{
		store: store,
		cfg:   &ModuleConfig{},
	})

	entrypoints, err := handler.authenticateEntrypoints(t.Context(), "token-b")
	if err != nil {
		t.Fatalf("authenticateEntrypoints() failed: %v", err)
	}
	if len(entrypoints) != 1 {
		t.Fatalf("authenticateEntrypoints() returned %d entrypoints, want 1", len(entrypoints))
	}
	if got := entrypoints[0].entrypoint.Name(); got != "handler_1" {
		t.Fatalf("authenticated entrypoint = %q, want %q", got, "handler_1")
	}
}

func TestWebhookEntrypointLookupFailureReturnsInternalServerError(t *testing.T) {
	handler := newWebhookHandler(&module{
		store: &failingGrafanaEntrypointStore{
			MockStore: mockstore.NewMockStore(mockstore.MockStoreData{}),
		},
		cfg: &ModuleConfig{},
	})
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{invalid json}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, http.StatusInternalServerError, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Failed to authenticate webhook") {
		t.Fatalf("response body %q does not contain authentication error", rec.Body.String())
	}
}

func TestWebhookResponse(t *testing.T) {
	tests := []struct {
		name           string
		alerts         []GrafanaAlert
		tokens         []string
		requestToken   string
		expectedStatus int
	}{
		{
			name:           "matching token with empty alerts",
			alerts:         []GrafanaAlert{},
			tokens:         []string{"secret-token"},
			requestToken:   "secret-token",
			expectedStatus: http.StatusOK,
		},
		{
			name: "single alert without entrypoints",
			alerts: []GrafanaAlert{
				{Status: "firing", Labels: map[string]string{"alertname": "TestAlert"}},
			},
			requestToken:   "secret-token",
			expectedStatus: http.StatusUnauthorized,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &ModuleConfig{
				WebhookPath: "/webhook",
			}

			store := newGrafanaEntrypointStore(t, tt.tokens...)

			m := &module{
				store:           store,
				taskQueue:       "test-queue",
				executeWorkflow: nil,
				cfg:             cfg,
			}

			handler := newWebhookHandler(m)

			payload := GrafanaWebhookPayload{
				Status: "firing",
				Alerts: tt.alerts,
			}
			payloadBytes, _ := json.Marshal(payload)

			req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(payloadBytes))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+tt.requestToken)

			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code != tt.expectedStatus {
				t.Errorf("got status %d, expected %d, body: %s", rr.Code, tt.expectedStatus, rr.Body.String())
			}
		})
	}
}

func TestNewAlertFromGrafanaAlert(t *testing.T) {
	startsAt := time.Date(2024, 1, 15, 10, 30, 0, 0, time.UTC)
	endsAt := time.Date(2024, 1, 15, 11, 30, 0, 0, time.UTC)

	grafanaAlert := GrafanaAlert{
		Status: "firing",
		Labels: map[string]string{
			"alertname": "DiskSpaceLow",
			"severity":  "critical",
			"env":       "production",
		},
		Annotations: map[string]string{
			"summary":     "Disk space is low",
			"description": "Server disk is at 95%",
		},
		StartsAt:     startsAt,
		EndsAt:       endsAt,
		Values:       map[string]any{"disk_percent": 95.5},
		Fingerprint:  "abc123",
		GeneratorURL: "http://grafana/alerting/rule/1",
		SilenceURL:   "http://grafana/alerting/silence/new",
		DashboardURL: "http://grafana/d/disk-metrics",
		PanelURL:     "http://grafana/d/disk-metrics?panelId=1",
		ImageURL:     "http://grafana/images/alert.png",
	}

	alert := NewAlertFromGrafanaAlert(grafanaAlert)

	if alert.Status != "firing" {
		t.Errorf("Status = %q, expected 'firing'", alert.Status)
	}
	if alert.AlertName != "DiskSpaceLow" {
		t.Errorf("AlertName = %q, expected 'DiskSpaceLow'", alert.AlertName)
	}
	if alert.Severity != "critical" {
		t.Errorf("Severity = %q, expected 'critical'", alert.Severity)
	}
	if alert.Labels["env"] != "production" {
		t.Errorf("Labels[env] = %q, expected 'production'", alert.Labels["env"])
	}
	if alert.Annotations["summary"] != "Disk space is low" {
		t.Errorf("Annotations[summary] = %q, expected 'Disk space is low'", alert.Annotations["summary"])
	}
	if !alert.StartsAt.Equal(startsAt) {
		t.Errorf("StartsAt = %v, expected %v", alert.StartsAt, startsAt)
	}
	if alert.Fingerprint != "abc123" {
		t.Errorf("Fingerprint = %q, expected 'abc123'", alert.Fingerprint)
	}
	if alert.GeneratorURL != "http://grafana/alerting/rule/1" {
		t.Errorf("GeneratorURL = %q, expected 'http://grafana/alerting/rule/1'", alert.GeneratorURL)
	}
}

func TestGetOnAlertWorkflowID(t *testing.T) {
	id := GetOnAlertWorkflowID("test.star", "my_handler", "fingerprint123")
	expected := "on_grafana_alert_test.star-my_handler-fingerprint123"
	if id != expected {
		t.Errorf("GetOnAlertWorkflowID() = %q, expected %q", id, expected)
	}
}

func TestConfigValidation(t *testing.T) {
	tests := []struct {
		name      string
		config    ModuleConfig
		wantError bool
	}{
		{
			name:      "valid empty config",
			config:    ModuleConfig{},
			wantError: false,
		},
		{
			name:      "valid with all fields",
			config:    ModuleConfig{WebhookPath: "/custom/webhook", MaxPayloadSize: 2048},
			wantError: false,
		},
		{
			name:      "invalid negative max payload size",
			config:    ModuleConfig{MaxPayloadSize: -1},
			wantError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if (err != nil) != tt.wantError {
				t.Errorf("Validate() error = %v, wantError %v", err, tt.wantError)
			}
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	cfg := &ModuleConfig{}

	if cfg.GetWebhookPath() != DefaultWebhookPath {
		t.Errorf("GetWebhookPath() = %q, expected %q", cfg.GetWebhookPath(), DefaultWebhookPath)
	}

	if cfg.GetMaxPayloadSize() != DefaultMaxPayloadSize {
		t.Errorf("GetMaxPayloadSize() = %d, expected %d", cfg.GetMaxPayloadSize(), DefaultMaxPayloadSize)
	}

	// Custom values should override defaults
	cfg.WebhookPath = "/custom"
	cfg.MaxPayloadSize = 2048

	if cfg.GetWebhookPath() != "/custom" {
		t.Errorf("GetWebhookPath() = %q, expected '/custom'", cfg.GetWebhookPath())
	}

	if cfg.GetMaxPayloadSize() != 2048 {
		t.Errorf("GetMaxPayloadSize() = %d, expected 2048", cfg.GetMaxPayloadSize())
	}
}

func TestExtractBearerToken(t *testing.T) {
	tests := []struct {
		name     string
		header   string
		expected string
	}{
		{
			name:     "valid bearer token",
			header:   "Bearer my-secret-token",
			expected: "my-secret-token",
		},
		{
			name:     "empty header",
			header:   "",
			expected: "",
		},
		{
			name:     "basic auth header",
			header:   "Basic dXNlcjpwYXNz",
			expected: "",
		},
		{
			name:     "bearer lowercase",
			header:   "bearer my-token",
			expected: "",
		},
		{
			name:     "bearer with extra spaces",
			header:   "Bearer  my-token",
			expected: " my-token",
		},
		{
			name:     "bearer only",
			header:   "Bearer ",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/webhook", nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}

			result := extractBearerToken(req)
			if result != tt.expected {
				t.Errorf("extractBearerToken() = %q, expected %q", result, tt.expected)
			}
		})
	}
}

func TestWebhookTokenValidation(t *testing.T) {
	tests := []struct {
		name            string
		requestToken    string
		configuredToken string
		shouldMatch     bool
	}{
		{
			name:            "matching token",
			requestToken:    "secret-token-123",
			configuredToken: "secret-token-123",
			shouldMatch:     true,
		},
		{
			name:            "same-length non-matching token",
			requestToken:    "secret-token-124",
			configuredToken: "secret-token-123",
			shouldMatch:     false,
		},
		{
			name:            "different-length non-matching token",
			requestToken:    "wrong-token",
			configuredToken: "secret-token-123",
			shouldMatch:     false,
		},
		{
			name:            "empty request token",
			requestToken:    "",
			configuredToken: "secret-token-123",
			shouldMatch:     false,
		},
		{
			name:            "empty configured token does not match empty request",
			requestToken:    "",
			configuredToken: "",
			shouldMatch:     false,
		},
		{
			name:            "whitespace configured token does not match",
			requestToken:    " ",
			configuredToken: " ",
			shouldMatch:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matches := webhookTokensMatch(tt.configuredToken, tt.requestToken)
			if matches != tt.shouldMatch {
				t.Errorf("token match = %v, expected %v", matches, tt.shouldMatch)
			}
		})
	}
}

func TestOnAlertRejectsEmptyWebhookToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
	}{
		{name: "empty", token: ""},
		{name: "whitespace", token: " \t\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mod := &module{}
			runtime := newGrafanaTestRuntime(t, mod)
			_, err := runtime.LoadScript(&scriptrt.Script{
				Name: "test.star",
				Contents: `
def handle_alert(alert):
    pass

grafana.on_alert("handler", register_workflow(handle_alert), ` + strconv.Quote(tt.token) + `)
`,
			})
			if err == nil {
				t.Fatal("LoadScript() succeeded, expected webhook_token validation error")
			}
			if !strings.Contains(err.Error(), "webhook_token must not be empty") {
				t.Fatalf("LoadScript() error = %v, expected webhook_token validation error", err)
			}
		})
	}
}

func TestOnAlertOptsWebhookToken(t *testing.T) {
	opts := onAlertOpts{
		AlertName:    "TestAlert",
		Severity:     "critical",
		Labels:       map[string]string{"env": "prod"},
		Status:       "firing",
		WebhookToken: "my-secret-token",
	}

	// Verify JSON serialization includes webhook_token
	data, err := json.Marshal(opts)
	if err != nil {
		t.Fatalf("failed to marshal onAlertOpts: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal JSON: %v", err)
	}

	if decoded["webhook_token"] != "my-secret-token" {
		t.Errorf("webhook_token = %v, expected 'my-secret-token'", decoded["webhook_token"])
	}
}
