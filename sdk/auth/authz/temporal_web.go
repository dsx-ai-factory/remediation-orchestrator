// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package authz

import (
	"errors"
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// TemporalWebAuthorizationPath is the stable Remediation Orchestrator endpoint for the NGINX
// auth_request subrequest that protects Temporal Web.
const TemporalWebAuthorizationPath = "/internal/authz/temporal"

// RegisterTemporalWebAuthorization registers the Temporal Web authorization
// endpoint. Temporal Web spans every tenant, so access is deployment-scoped;
// enforcement is checked separately so an allow-all authorizer cannot grant it.
func RegisterTemporalWebAuthorization(mux *AuthorizedMux) {
	authorizer := mux.Authorizer()
	mux.HandlePublicFunc("GET "+TemporalWebAuthorizationPath, func(w http.ResponseWriter, r *http.Request) {
		if token.ClaimsFromContext(r.Context()) == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		if !Enforced(authorizer) {
			w.WriteHeader(http.StatusForbidden)
			return
		}

		err := authorizer.Authorize(r.Context(), rbac.ScopeSiteAdmin)
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		var unauthorizedErr *UnauthorizedError
		if errors.As(err, &unauthorizedErr) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		w.WriteHeader(http.StatusForbidden)
	})
}
