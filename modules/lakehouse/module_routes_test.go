// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package lakehouse

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/lakehouse/cdc"
)

// The moduleloader discovers routes ONLY through this interface
// (moduleloader_toml.go scopedRouteProvider); a module that stops satisfying
// it is silently skipped and every route 404s. Keep this assertion in sync
// with the loader's contract.
var _ interface {
	RegisterAuthorizedRoutes(*authz.AuthorizedMux)
} = (*Module)(nil)

// denyAll authorizes nothing, so a routed request returns the authz failure
// (not 404) without ever invoking the handler — which lets the test prove
// registration on a zero-value Service with no Temporal/DB dependencies.
type denyAll struct{}

func (denyAll) Authorize(context.Context, string) error { return &authz.ForbiddenError{} }
func (denyAll) IsEnforced() bool                        { return true }

// TestCDCRoutesRegisteredThroughLoaderContract asserts every CDC control route
// is reachable via RegisterAuthorizedRoutes: registered routes are rejected by
// the authorizer (proving the pattern exists and is scoped), unregistered
// paths 404.
func TestCDCRoutesRegisteredThroughLoaderContract(t *testing.T) {
	inner := http.NewServeMux()
	mux := authz.NewAuthorizedMux(router.WithRouteTags(inner), denyAll{})

	mod := &Module{svc: &cdc.Service{}}
	mod.RegisterAuthorizedRoutes(mux)

	routes := []struct{ method, path string }{
		{http.MethodPost, "/lakehouse/cdc/start"},
		{http.MethodPost, "/lakehouse/cdc/stop"},
		{http.MethodGet, "/lakehouse/cdc/status"},
		{http.MethodPost, "/lakehouse/cdc/prepare-source"},
		{http.MethodPost, "/lakehouse/cdc/clean-source"},
	}
	for _, r := range routes {
		rec := httptest.NewRecorder()
		inner.ServeHTTP(rec, httptest.NewRequest(r.method, r.path, nil))
		if rec.Code == http.StatusNotFound {
			t.Errorf("%s %s: got 404 — route not registered through the loader contract", r.method, r.path)
		}
		if rec.Code == http.StatusOK {
			t.Errorf("%s %s: got 200 from a deny-all authorizer — route registered without a scope", r.method, r.path)
		}
	}

	rec := httptest.NewRecorder()
	inner.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/lakehouse/cdc/nonexistent", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unregistered path: want 404, got %d", rec.Code)
	}
}
