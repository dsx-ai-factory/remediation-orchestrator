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
	"embed"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
)

/*
ui.go includes the base UI functionality for the insights module.
It handles route registration and shared resources for UI pages.
*/

//go:embed templates/*
var templateFS embed.FS

func (mod *Module) RegisterAuthorizedRoutes(mux *authz.AuthorizedMux) {
	mod.apiRegisterRoutes(mux)
	mod.uiRegisterRoutes(mux)
}

// uiRegisterRoutes registers all UI routes for the insights module
func (mod *Module) uiRegisterRoutes(mux *authz.AuthorizedMux) {
	mod.registerHostDeterminationRoutes(mux)

	mod.registerOperatorDashboardRoutes(mux)

	mod.registerLegacyRoutes(mux)
}

// registerLegacyRoutes registers legacy routes that redirect to new locations.
// The redirect is temporary so browsers do not cache it permanently.
func (mod *Module) registerLegacyRoutes(mux *authz.AuthorizedMux) {
	for _, path := range []string{"GET /validation/reports", "GET /insights/reports/validation-flow"} {
		mux.HandleFunc(path, rbac.ScopeNodeView, func(w http.ResponseWriter, r *http.Request) {
			target := "/dashboards/operator"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusFound)
		})
	}
}
