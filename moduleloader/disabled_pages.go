// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package moduleloader

import (
	"embed"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

//go:embed templates/module_not_enabled.html
var templateFS embed.FS

// registerDisabledModulePages serves a styled "not enabled for this tenant"
// page under the page prefix of each registered module a tenant does not load.
// The default tenant merges the static compile-time UI registry, so its nav
// advertises a module's pages even when its config omits the module; without
// this a click lands on a prefix with no route and returns a bare stdlib 404.
//
// It runs only on the per-tenant dynamic mux, never the static boot mux (which
// is matched first), so a tenant that does configure the module keeps its real
// routes rather than having them shadowed. Only GETs under the page prefix are
// handled. Non-page endpoints under the prefix (exports, downloads, htmx
// fragments) intentionally get the same styled 404, since machine clients key
// on the status code rather than the body.
func registerDisabledModulePages(authMux *authz.AuthorizedMux, mods map[string]scriptrt.Module) {
	if authMux == nil {
		return
	}
	for _, r := range modules.RegisteredConstructs() {
		if r.PagePrefix == "" {
			continue
		}
		if _, ok := mods[r.Name]; ok {
			continue
		}
		disabled := moduleDisabledHandler(r)
		authMux.HandlePublic("GET "+r.PagePrefix, disabled)
		authMux.HandlePublic("GET "+r.PagePrefix+"/", disabled)
	}
}

// moduleDisabledHandler renders the not-enabled page for r as a 404. It goes
// through the shared layout because the request context is already
// tenant-enriched by the time tenant routing runs.
func moduleDisabledHandler(r modules.Registered) http.Handler {
	descriptor, _ := modules.GetModuleConfigDescriptor(r.Name)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, err := htmlutil.RenderTemplateBytes(req.Context(), templateFS, "templates/module_not_enabled.html", htmlutil.MapPage{
			"Title":       r.PageName,
			"DisplayName": descriptor.DisplayName,
		})
		if err != nil {
			http.Error(w, "unable to render page", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write(body)
	})
}
