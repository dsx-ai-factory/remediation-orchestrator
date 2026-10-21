// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
)

type recordingMux struct {
	patterns []string
}

func (m *recordingMux) Handle(pattern string, _ http.Handler) {
	m.patterns = append(m.patterns, pattern)
}

func (m *recordingMux) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
}

func TestModule_RegisterAuthorizedRoutes(t *testing.T) {
	mux := &recordingMux{}

	(&Module{}).RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))

	want := []string{
		"GET /api/v1/insights/host_determination",
		"GET /api/v1/insights/irregular_hosts",
		"GET /api/v1/insights/recidivous_hosts",
		"GET /api/v1/insights/node_routed",
		"GET /insights/host-determination",
		"GET /dashboards/operator",
		"GET /validation/reports",
		"GET /insights/reports/validation-flow",
	}
	if !slices.Equal(mux.patterns, want) {
		t.Fatalf("registered routes = %v, want %v", mux.patterns, want)
	}
}

func TestRetiredReportRoutes(t *testing.T) {
	mux := http.NewServeMux()
	(&Module{}).RegisterAuthorizedRoutes(authz.NewAuthorizedMux(mux, authz.NewAllowAllAuthorizer()))
	for _, path := range []string{"/validation/reports", "/insights/reports/validation-flow"} {
		for _, query := range []string{"", "?tenant=example", "?tenant=example&range=7d"} {
			request := httptest.NewRequest(http.MethodGet, path+query, nil)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)
			if response.Code != http.StatusFound || response.Header().Get("Location") != "/dashboards/operator"+query {
				t.Errorf("%s%s: status %d location %q", path, query, response.Code, response.Header().Get("Location"))
			}
		}
	}
	// The stage and tab routes served page fragments loaded by the report
	// itself, so they have no destination to redirect to.
	for _, path := range []string{"/insights/reports/validation-flow/stage/demo", "/insights/reports/validation-flow/tab/demo"} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, response.Code)
		}
	}
	ui := (&Module{}).RegisterUI()
	for _, item := range ui.NavItems {
		for _, child := range item.Children {
			if child.Path == "/insights/reports/validation-flow" {
				t.Error("retired report remains in navigation")
			}
		}
	}
}
