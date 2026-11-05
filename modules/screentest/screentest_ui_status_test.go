// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/results"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
)

func TestArtifactNotFoundResponseFormats(t *testing.T) {
	m := &Module{
		logger:               slogt.New(t),
		presignedURLProvider: &stubPresignedURLProvider{},
		resultsStore: &stubResultsStore{
			getArtifactFn: func(int64) (*results.ScreentestRunArtifact, error) {
				return nil, results.ErrArtifactNotFound
			},
			getSummaryFn: func(int64) (*results.ScreentestRunSummary, error) {
				return nil, results.ErrSummaryNotFound
			},
		},
	}
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))
	for _, test := range []struct {
		name    string
		path    string
		accept  string
		message string
		page    bool
	}{
		{name: "browser view", path: "/screen-test/run-artifacts/1/view", accept: "text/html", page: true},
		{name: "JSON caller on view", path: "/screen-test/run-artifacts/1/view", accept: "application/json", message: "artifact not found"},
		{name: "API HTML caller", path: "/api/v1/screen-test/run-artifacts/1/download-url", accept: "text/html", message: "artifact not found"},
		{name: "JSON endpoint outside API prefix", path: "/screen-test/results/1/json", accept: "text/html", message: "summary not found"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, test.path, nil)
			r.Header.Set("Accept", test.accept)
			r.Header.Set("Sec-Fetch-Dest", "document")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404", w.Code)
			}
			if test.page {
				if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(w.Body.String(), "Page not found.") {
					t.Fatalf("missing rendered 404 page: %s", w.Body.String())
				}
			} else if w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != test.message+"\n" {
				t.Fatalf("payload changed: headers=%v, body=%q", w.Header(), w.Body.String())
			}
		})
	}
}

func TestArtifactServiceUnavailableResponses(t *testing.T) {
	for _, dependency := range []string{"object storage", "results store"} {
		t.Run(dependency, func(t *testing.T) {
			m := &Module{logger: slogt.New(t)}
			if dependency == "object storage" {
				m.resultsStore = &stubResultsStore{}
			} else {
				m.presignedURLProvider = &stubPresignedURLProvider{}
			}
			mux := http.NewServeMux()
			m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))
			for _, target := range []string{
				"/screen-test/results/1/artifacts",
				"/screen-test/results/1/artifacts/view",
				"/screen-test/run-artifacts/1/download",
				"/screen-test/run-artifacts/1/view",
			} {
				t.Run(target, func(t *testing.T) {
					for _, request := range []struct {
						name   string
						accept string
						header string
						value  string
						page   bool
					}{
						{name: "navigation", accept: "text/html", header: "Sec-Fetch-Dest", value: "document", page: true},
						{name: "JSON client", accept: "application/json"},
						{name: "background fetch", accept: "text/html", header: "Sec-Fetch-Dest", value: "empty"},
						{name: "HTMX", accept: "text/html", header: "HX-Request", value: "true"},
					} {
						t.Run(request.name, func(t *testing.T) {
							r := httptest.NewRequest(http.MethodGet, target, nil)
							r.Header.Set("Accept", request.accept)
							if request.header != "" {
								r.Header.Set(request.header, request.value)
							}
							w := httptest.NewRecorder()
							mux.ServeHTTP(w, r)
							if w.Code != http.StatusServiceUnavailable {
								t.Fatalf("status = %d, want 503", w.Code)
							}
							message := dependency + " not configured"
							if request.page {
								if w.Header().Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(w.Body.String(), "Service unavailable.") || !strings.Contains(w.Body.String(), message) {
									t.Fatalf("missing rendered 503 page with diagnostic: %s", w.Body.String())
								}
							} else if w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != message+"\n" {
								t.Fatalf("payload changed: %q", w.Body.String())
							}
						})
					}
				})
			}
		})
	}
}

func TestArtifactAPIServiceUnavailablePreservesPayload(t *testing.T) {
	m := &Module{logger: slogt.New(t)}
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))
	for target, message := range map[string]string{
		"/api/v1/screen-test/runs/example/artifacts":       "results store not configured",
		"/api/v1/screen-test/run-artifacts/1/download-url": "object storage not configured",
		"/screen-test/results/1/json":                      "object storage not configured",
	} {
		t.Run(target, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, target, nil)
			r.Header.Set("Accept", "text/html")
			r.Header.Set("Sec-Fetch-Dest", "document")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusServiceUnavailable || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != message+"\n" {
				t.Fatalf("API response changed: status=%d, headers=%v, body=%q", w.Code, w.Header(), w.Body.String())
			}
		})
	}
}
