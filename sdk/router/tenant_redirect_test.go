// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package router

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

func TestTenantRedirectHandler(t *testing.T) {
	tests := []struct {
		name             string
		target           string
		requestPath      string
		expectedLocation string
	}{
		{
			name:             "no tenant param - simple target",
			target:           "/monitor",
			requestPath:      "/",
			expectedLocation: "/monitor",
		},
		{
			name:             "no tenant param - target with query params",
			target:           "/indexer/workflow_runs?dir=desc&sort=started_at",
			requestPath:      "/",
			expectedLocation: "/indexer/workflow_runs?dir=desc&sort=started_at",
		},
		{
			name:             "tenant param preserved - simple target",
			target:           "/monitor",
			requestPath:      "/?tenant=pdx-prod",
			expectedLocation: "/monitor?tenant=pdx-prod",
		},
		{
			name:             "tenant param preserved - target with existing query params",
			target:           "/indexer/workflow_runs?dir=desc&sort=started_at",
			requestPath:      "/?tenant=pdx-prod",
			expectedLocation: "/indexer/workflow_runs?dir=desc&sort=started_at&tenant=pdx-prod",
		},
		{
			name:             "tenant param with special characters is escaped",
			target:           "/monitor",
			requestPath:      "/?tenant=my+tenant",
			expectedLocation: "/monitor?tenant=my+tenant",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := TenantRedirectHandler(tt.target)
			req := httptest.NewRequest("GET", tt.requestPath, nil)
			rr := httptest.NewRecorder()

			handler.ServeHTTP(rr, req)

			if rr.Code != http.StatusTemporaryRedirect {
				t.Errorf("expected status %d, got %d", http.StatusTemporaryRedirect, rr.Code)
			}

			location := rr.Header().Get("Location")
			if location != tt.expectedLocation {
				t.Errorf("expected location %q, got %q", tt.expectedLocation, location)
			}
		})
	}
}

func TestPrefixRedirectHandler(t *testing.T) {
	tests := []struct {
		name             string
		requestPath      string
		expectedLocation string
	}{
		{
			name:             "exact prefix",
			requestPath:      "/old/agents",
			expectedLocation: "/new/agents",
		},
		{
			name:             "subpath and query preserved",
			requestPath:      "/old/agents/wf-1?run_id=run-1&tenant=default",
			expectedLocation: "/new/agents/wf-1?run_id=run-1&tenant=default",
		},
		{
			name:             "escaped segments preserved",
			requestPath:      "/old/agents/wf%2Fone%20two?run_id=run%26id",
			expectedLocation: "/new/agents/wf%2Fone%20two?run_id=run%26id",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := PrefixRedirectHandler("/old/agents", "/new/agents")
			req := httptest.NewRequest(http.MethodGet, tt.requestPath, nil)
			rr := httptest.NewRecorder()

			handler.ServeHTTP(rr, req)

			if rr.Code != http.StatusMovedPermanently {
				t.Errorf("expected status %d, got %d", http.StatusMovedPermanently, rr.Code)
			}
			if location := rr.Header().Get("Location"); location != tt.expectedLocation {
				t.Errorf("expected location %q, got %q", tt.expectedLocation, location)
			}
		})
	}
}

func TestRequestWithTenantQuery(t *testing.T) {
	tenantUUID := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	tests := []struct {
		name      string
		target    string
		tenantCtx *tenant.TenantContext
		wantQuery url.Values
		wantSame  bool
	}{
		{
			name:   "preserves an explicit tenant",
			target: "/dashboard?tenant=explicit-tenant&period=30d",
			tenantCtx: &tenant.TenantContext{
				SelectedTenants: []uuid.UUID{tenantUUID},
				TenantID:        "context-tenant",
			},
			wantQuery: url.Values{
				"tenant": {"explicit-tenant"},
				"period": {"30d"},
			},
			wantSame: true,
		},
		{
			name:   "uses the human-readable tenant ID",
			target: "/dashboard",
			tenantCtx: &tenant.TenantContext{
				SelectedTenants: []uuid.UUID{tenantUUID},
				TenantID:        "tenant-a",
			},
			wantQuery: url.Values{"tenant": {"tenant-a"}},
		},
		{
			name:      "falls back to the tenant UUID",
			target:    "/dashboard",
			tenantCtx: &tenant.TenantContext{SelectedTenants: []uuid.UUID{tenantUUID}},
			wantQuery: url.Values{"tenant": {tenantUUID.String()}},
		},
		{
			name:   "preserves unrelated query parameters",
			target: "/dashboard?filter=one&filter=two&period=7d",
			tenantCtx: &tenant.TenantContext{
				SelectedTenants: []uuid.UUID{tenantUUID},
				TenantID:        "tenant-a",
			},
			wantQuery: url.Values{
				"tenant": {"tenant-a"},
				"filter": {"one", "two"},
				"period": {"7d"},
			},
		},
		{
			name:      "returns the original request without tenant context",
			target:    "/dashboard?period=30d",
			wantQuery: url.Values{"period": {"30d"}},
			wantSame:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.target, nil)
			if tt.tenantCtx != nil {
				req = req.WithContext(tenant.NewContext(req.Context(), tt.tenantCtx))
			}
			originalURL := req.URL.String()

			got := RequestWithTenantQuery(req)

			if (got == req) != tt.wantSame {
				t.Errorf("returned original request = %t, want %t", got == req, tt.wantSame)
			}
			if !tt.wantSame && got.URL == req.URL {
				t.Error("returned request shares the original URL")
			}
			if gotQuery := got.URL.Query(); !reflect.DeepEqual(gotQuery, tt.wantQuery) {
				t.Errorf("query = %v, want %v", gotQuery, tt.wantQuery)
			}
			if gotOriginalURL := req.URL.String(); gotOriginalURL != originalURL {
				t.Errorf("original request URL = %q, want %q", gotOriginalURL, originalURL)
			}
		})
	}
}
