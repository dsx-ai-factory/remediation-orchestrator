// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalcodec

import (
	"net/http"

	"go.temporal.io/sdk/converter"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// EndpointPath is the codec endpoint to configure in the same-origin Temporal UI.
const EndpointPath = "/api/v1/temporal-codec"

// RegisterRoutes exposes the SDK codec protocol on Maestro's existing HTTP server.
// View permissions are sufficient because these requests don't access any state
// outside the request.
func RegisterRoutes(mux *authz.AuthorizedMux, compress bool) {
	handler := converter.NewPayloadCodecHTTPHandler(newCodec(compress, sourceHTTP))
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token.ClaimsFromContext(r.Context()) == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !authz.Enforced(mux.Authorizer()) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		handler.ServeHTTP(w, r)
	})
	for _, operation := range []string{"encode", "decode"} {
		mux.HandleScoped("POST "+EndpointPath+"/"+operation, rbac.ScopeWorkflowView, guarded)
	}
}
