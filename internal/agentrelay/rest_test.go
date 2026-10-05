// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package agentrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"
)

type staticTokenSource string

func (s staticTokenSource) Token(context.Context) (string, error) { return string(s), nil }

func TestHandlerRelaysNICoRequest(t *testing.T) {
	var gotRequest *http.Request
	var gotBody []byte
	nico := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequest = r
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"machine-1"}`))
	}))
	t.Cleanup(nico.Close)

	h := newTestHandler(t, nico.URL)
	relay := RESTRequest{
		RequestID: "request-1",
		Method:    http.MethodPatch,
		Path:      "v2/org/example/nico/machine/machine-1",
		Query:     map[string][]string{"label": {"first", "second"}},
		Headers:   map[string]string{"x-request-id": "request-1"},
		BodyJSON:  json.RawMessage(`{"setMaintenanceMode":true}`),
	}
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, requestForRelay(t, relay))

	if recorder.Code != http.StatusOK {
		t.Fatalf("relay status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	if gotRequest == nil {
		t.Fatal("NICo request was not sent")
	}
	if got := gotRequest.Method; got != http.MethodPatch {
		t.Errorf("NICo method = %q, want PATCH", got)
	}
	if got := gotRequest.URL.Path; got != "/v2/org/example/nico/machine/machine-1" {
		t.Errorf("NICo path = %q", got)
	}
	if got := gotRequest.URL.Query()["label"]; len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Errorf("NICo query label = %q, want [first second]", got)
	}
	if got := gotRequest.Header.Get("Authorization"); got != "Bearer agent-token" {
		t.Errorf("NICo Authorization = %q, want Agent token", got)
	}
	if got := gotRequest.Header.Get("X-Request-ID"); got != "request-1" {
		t.Errorf("NICo X-Request-ID = %q, want request-1", got)
	}
	if got := string(gotBody); got != `{"setMaintenanceMode":true}` {
		t.Errorf("NICo body = %s", got)
	}

	var response RESTResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode relay response: %v", err)
	}
	if response.RequestID != "request-1" || response.StatusCode != http.StatusCreated || string(response.BodyJSON) != `{"id":"machine-1"}` {
		t.Errorf("relay response = %#v", response)
	}
}

func TestRESTExecutorCanBeCalledWithoutInboundServer(t *testing.T) {
	nico := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Request-ID"); got != "direct-request" {
			t.Errorf("NICo X-Request-ID = %q, want direct-request", got)
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"accepted"}`))
	}))
	t.Cleanup(nico.Close)
	metrics := newTestMetrics(t)
	executor, err := NewRESTExecutor(RESTConfig{
		NICoBaseURL: nico.URL,
		Tokens:      staticTokenSource("agent-token"),
		Metrics:     metrics,
	})
	if err != nil {
		t.Fatalf("NewRESTExecutor() error = %v", err)
	}

	response, err := executor.Execute(context.Background(), RESTRequest{
		RequestID: "direct-request",
		Method:    http.MethodPost,
		Path:      "v2/org/example/nico/machine",
		BodyJSON:  json.RawMessage(`{"name":"machine-1"}`),
	})
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if response.StatusCode != http.StatusAccepted || string(response.BodyJSON) != `{"status":"accepted"}` {
		t.Fatalf("Execute() response = %#v", response)
	}
}

func TestRESTHandlerRecordsRequestMetrics(t *testing.T) {
	metrics, reader := newCollectingTestMetrics(t)
	nico := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(nico.Close)

	executor, err := NewRESTExecutor(RESTConfig{
		NICoBaseURL: nico.URL,
		Tokens:      staticTokenSource("agent-token"),
		Metrics:     metrics,
	})
	if err != nil {
		t.Fatalf("NewRESTExecutor() error = %v", err)
	}
	h, err := NewRESTHandler(executor, slogt.New(t), metrics)
	if err != nil {
		t.Fatalf("NewRESTHandler() error = %v", err)
	}
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, requestForRelay(t, RESTRequest{
		RequestID: "request-metrics", Method: http.MethodGet, Path: "v2/org/example/nico/machine",
	}))

	assertRequestMetrics(t, reader, protocolREST, http.MethodGet, "204")
}

func TestRESTStatusPrefersRelayFailure(t *testing.T) {
	if got := restStatus(http.StatusBadGateway, http.StatusOK); got != "502" {
		t.Errorf("restStatus(502, 200) = %q, want 502", got)
	}
}

func TestHandlerPreservesNICoAuthorizationAndLookupErrors(t *testing.T) {
	for _, statusCode := range []int{
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusConflict,
	} {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			nico := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(statusCode)
				_, _ = w.Write([]byte(`{"error":"nico error"}`))
			}))
			t.Cleanup(nico.Close)

			recorder := httptest.NewRecorder()
			newTestHandler(t, nico.URL).ServeHTTP(recorder, requestForRelay(t, RESTRequest{
				RequestID: "request-2", Method: http.MethodGet, Path: "v2/org/example/nico/machine/machine-1",
			}))

			var response RESTResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode relay response: %v", err)
			}
			if response.StatusCode != statusCode || string(response.BodyJSON) != `{"error":"nico error"}` {
				t.Errorf("relay response = %#v", response)
			}
		})
	}
}

func TestHandlerRejectsUnsafeRelayRequests(t *testing.T) {
	h := newTestHandler(t, "https://nico.example.test")
	valid := relayRESTRequest{
		APIVersion: relayAPIVersion, TargetService: nicoRESTRelayTarget,
		RESTRequest: RESTRequest{RequestID: "request-3", Method: http.MethodGet, Path: "v2/org/example/nico/machine"},
	}
	cases := []struct {
		name   string
		mutate func(*relayRESTRequest)
	}{
		{name: "wrong API version", mutate: func(r *relayRESTRequest) { r.APIVersion = "v2" }},
		{name: "wrong target", mutate: func(r *relayRESTRequest) { r.TargetService = "other" }},
		{name: "empty method", mutate: func(r *relayRESTRequest) { r.Method = "" }},
		{name: "absolute path", mutate: func(r *relayRESTRequest) { r.Path = "https://outside.example.test/secret" }},
		{name: "path traversal", mutate: func(r *relayRESTRequest) { r.Path = "v2/../secret" }},
		{name: "arbitrary header", mutate: func(r *relayRESTRequest) { r.Headers = map[string]string{"Authorization": "Bearer caller-token"} }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			relay := valid
			tt.mutate(&relay)
			recorder := httptest.NewRecorder()
			h.ServeHTTP(recorder, requestForEnvelope(t, relay))
			if recorder.Code != http.StatusBadRequest {
				t.Errorf("relay status = %d, want 400: %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestHandlerRejectsOversizedRequest(t *testing.T) {
	h := newTestHandler(t, "https://nico.example.test")
	payload := `{"api_version":"v1","request_id":"request-4","target_service":"nico_rest","method":"POST","path":"v2/org/example/nico/machine","body_json":"` + strings.Repeat("x", maxRelayRequestBytes) + `"}`
	request := httptest.NewRequest(http.MethodPost, "/v1/relay/rest", strings.NewReader(payload))
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("relay status = %d, want 413: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandlerRejectsTrailingJSON(t *testing.T) {
	body, err := json.Marshal(relayRESTRequest{
		APIVersion: relayAPIVersion, TargetService: nicoRESTRelayTarget,
		RESTRequest: RESTRequest{RequestID: "request-7", Method: http.MethodGet, Path: "v2/org/example/nico/machine/machine-1"},
	})
	if err != nil {
		t.Fatalf("marshal relay request: %v", err)
	}
	for _, tt := range []struct {
		name      string
		suffix    string
		wantError string
	}{
		{name: "second JSON object", suffix: "{}", wantError: "one JSON object"},
		{name: "malformed data", suffix: " invalid", wantError: "decode relay request"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			newTestHandler(t, "https://nico.example.test").ServeHTTP(
				recorder,
				httptest.NewRequest(http.MethodPost, relayRESTPath, strings.NewReader(string(body)+tt.suffix)),
			)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("relay status = %d, want 400: %s", recorder.Code, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), tt.wantError) {
				t.Errorf("relay error = %q, want %q", recorder.Body.String(), tt.wantError)
			}
		})
	}
}

func TestHandlerRejectsUnexpectedPath(t *testing.T) {
	recorder := httptest.NewRecorder()
	newTestHandler(t, "https://nico.example.test").ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/unexpected", nil))
	if recorder.Code != http.StatusNotFound {
		t.Errorf("relay status = %d, want 404: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandlerRejectsOversizedNICoResponse(t *testing.T) {
	nico := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxRelayResponseBytes+1)))
	}))
	t.Cleanup(nico.Close)

	recorder := httptest.NewRecorder()
	newTestHandler(t, nico.URL).ServeHTTP(recorder, requestForRelay(t, RESTRequest{
		RequestID: "request-5", Method: http.MethodGet, Path: "v2/org/example/nico/machine/machine-1",
	}))
	if recorder.Code != http.StatusBadGateway {
		t.Errorf("relay status = %d, want 502: %s", recorder.Code, recorder.Body.String())
	}
}

func TestHandlerRejectsNonJSONNICoResponse(t *testing.T) {
	nico := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("service unavailable"))
	}))
	t.Cleanup(nico.Close)

	metrics := newTestMetrics(t)
	executor, err := NewRESTExecutor(RESTConfig{
		NICoBaseURL: nico.URL,
		Tokens:      staticTokenSource("agent-token"),
		Metrics:     metrics,
	})
	if err != nil {
		t.Fatalf("NewRESTExecutor() error = %v", err)
	}
	var logs bytes.Buffer
	h, err := NewRESTHandler(executor, slog.New(slog.NewJSONHandler(&logs, nil)), metrics)
	if err != nil {
		t.Fatalf("NewRESTHandler() error = %v", err)
	}
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, requestForRelay(t, RESTRequest{
		RequestID: "request-6", Method: http.MethodGet, Path: "v2/org/example/nico/machine/machine-1",
	}))
	if recorder.Code != http.StatusBadGateway {
		t.Errorf("relay status = %d, want 502: %s", recorder.Code, recorder.Body.String())
	}
	var logRecord map[string]any
	if err := json.Unmarshal(logs.Bytes(), &logRecord); err != nil {
		t.Fatalf("decode relay log: %v", err)
	}
	if got := logRecord["upstream_status_code"]; got != float64(http.StatusServiceUnavailable) {
		t.Errorf("upstream_status_code = %v, want %d", got, http.StatusServiceUnavailable)
	}
}

func TestNewValidatesFixedNICoTarget(t *testing.T) {
	for _, baseURL := range []string{"", "ftp://nico.example.test", "https://nico.example.test?query=value"} {
		if _, err := NewRESTExecutor(RESTConfig{
			NICoBaseURL: baseURL,
			Tokens:      staticTokenSource("token"),
			Metrics:     newTestMetrics(t),
		}); err == nil {
			t.Errorf("NewRESTExecutor(%q) succeeded, want error", baseURL)
		}
	}
}

func newTestHandler(t *testing.T, nicoURL string) *RESTHandler {
	t.Helper()
	metrics := newTestMetrics(t)
	executor, err := NewRESTExecutor(RESTConfig{
		NICoBaseURL: nicoURL,
		Tokens:      staticTokenSource("agent-token"),
		Metrics:     metrics,
	})
	if err != nil {
		t.Fatalf("NewRESTExecutor: %v", err)
	}
	h, err := NewRESTHandler(executor, slogt.New(t), metrics)
	if err != nil {
		t.Fatalf("NewRESTHandler: %v", err)
	}
	return h
}

func requestForRelay(t *testing.T, relay RESTRequest) *http.Request {
	t.Helper()
	return requestForEnvelope(t, relayRESTRequest{
		APIVersion:    relayAPIVersion,
		TargetService: nicoRESTRelayTarget,
		RESTRequest:   relay,
	})
}

func requestForEnvelope(t *testing.T, relay relayRESTRequest) *http.Request {
	t.Helper()
	body, err := json.Marshal(relay)
	if err != nil {
		t.Fatalf("marshal relay request: %v", err)
	}
	request := httptest.NewRequest(http.MethodPost, "/v1/relay/rest", strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	return request
}

func TestUpstreamURLRetainsBasePath(t *testing.T) {
	h := newTestHandler(t, "https://nico.example.test/api")
	got, err := h.executor.upstreamURL("v2/org/example/nico/machine", map[string][]string{"siteId": {"site-1"}})
	if err != nil {
		t.Fatalf("upstreamURL: %v", err)
	}
	want := &url.URL{Scheme: "https", Host: "nico.example.test", Path: "/api/v2/org/example/nico/machine", RawQuery: "siteId=site-1"}
	if got.String() != want.String() {
		t.Errorf("upstream URL = %q, want %q", got, want)
	}
}

func TestUpstreamURLPreservesEscapedPathSegments(t *testing.T) {
	h := newTestHandler(t, "https://nico.example.test")
	got, err := h.executor.upstreamURL("v2/org/example/nico/machine/machine%2F1", nil)
	if err != nil {
		t.Fatalf("upstreamURL: %v", err)
	}
	if got := got.EscapedPath(); got != "/v2/org/example/nico/machine/machine%2F1" {
		t.Errorf("escaped upstream path = %q", got)
	}
}
