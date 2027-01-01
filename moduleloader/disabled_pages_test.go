// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// TestRegisterDisabledModulePages drives the shared page through screentest, the
// registered module that declares a page prefix.
func TestRegisterDisabledModulePages(t *testing.T) {
	serve := func(mods map[string]scriptrt.Module, method, target string) *httptest.ResponseRecorder {
		inner := http.NewServeMux()
		authMux := authz.NewAuthorizedMux(inner, authz.NewAllowAllAuthorizer())
		registerDisabledModulePages(authMux, mods)
		rec := httptest.NewRecorder()
		inner.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
		return rec
	}

	const notEnabledMarker = "isn't enabled for this tenant"

	fakeScreentest := scriptrt.ModuleFunc("screentest", func(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
		return scriptrt.StarDict{}
	})

	t.Run("absent screentest serves the not-enabled page across the UI prefix", func(t *testing.T) {
		for _, target := range []string{"/screen-test", "/screen-test/new", "/screen-test/status/wf-1"} {
			rec := serve(map[string]scriptrt.Module{}, http.MethodGet, target)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404", target, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), notEnabledMarker) {
				t.Errorf("%s did not render the not-enabled page", target)
			}
		}
	})

	t.Run("the page names the module from its config and descriptor", func(t *testing.T) {
		body := serve(map[string]scriptrt.Module{}, http.MethodGet, "/screen-test").Body.String()
		for _, want := range []string{
			"Screen Tests isn't enabled for this tenant",
			"The Screen Test Module hasn't been set up for this tenant.",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("page is missing %q; body = %q", want, body)
			}
		}
	})

	t.Run("non-screentest path stays a bare 404", func(t *testing.T) {
		rec := serve(map[string]scriptrt.Module{}, http.MethodGet, "/slurm/nodes")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if strings.Contains(rec.Body.String(), notEnabledMarker) {
			t.Error("non-screentest path served the screentest not-enabled page; fallback is not scoped")
		}
	})

	t.Run("the JSON api prefix is not intercepted", func(t *testing.T) {
		rec := serve(map[string]scriptrt.Module{}, http.MethodGet, "/api/v1/screen-test/node-health-history")
		if strings.Contains(rec.Body.String(), notEnabledMarker) {
			t.Error("api path served the HTML not-enabled page; fallback must be limited to the UI prefix")
		}
	})

	t.Run("non-GET requests fall through instead of rendering the page", func(t *testing.T) {
		// The fallback registers GET-only patterns by design: a disabled tenant
		// has no screentest POST endpoints to answer for, and the friendly page
		// only makes sense for a navigation. This pins that so a later change
		// does not quietly broaden it to every method.
		rec := serve(map[string]scriptrt.Module{}, http.MethodPost, "/screen-test/start")
		if strings.Contains(rec.Body.String(), notEnabledMarker) {
			t.Error("POST served the not-enabled page; the fallback is GET-only by design")
		}
	})

	t.Run("present screentest registers no fallback so real routes are not shadowed", func(t *testing.T) {
		rec := serve(map[string]scriptrt.Module{screentest.ModuleName: fakeScreentest}, http.MethodGet, "/screen-test/new")
		if strings.Contains(rec.Body.String(), notEnabledMarker) {
			t.Error("fallback registered while screentest is present; a real tenant's routes would be shadowed")
		}
	})
}

// TestBuildHTTPMuxFromTOMLServesScreentestDisabledPage is the wiring regression
// guard: it drives the real per-tenant mux builder with a config that has no
// screentest module and asserts the not-enabled page is served. It fails if the
// registerDisabledModulePages call is ever dropped from BuildHTTPMuxFromTOML,
// which the direct-call unit test above cannot catch.
func TestBuildHTTPMuxFromTOMLServesScreentestDisabledPage(t *testing.T) {
	t.Parallel()

	result, err := BuildHTTPMuxFromTOML(slogt.New(t), ``, NoopModuleInfra())
	if err != nil {
		t.Fatalf("BuildHTTPMuxFromTOML() error = %v", err)
	}

	rec := httptest.NewRecorder()
	result.Mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/screen-test/new", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
	if !strings.Contains(rec.Body.String(), "isn't enabled for this tenant") {
		t.Fatalf("built mux did not serve the screentest not-enabled page; body = %q", rec.Body.String())
	}
}
