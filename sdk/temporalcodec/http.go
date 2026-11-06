// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalcodec

import (
	"fmt"
	"net/http"

	"go.temporal.io/sdk/converter"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/token"
)

// EndpointPath is the codec endpoint to configure in the same-origin Temporal UI.
const EndpointPath = "/api/v1/temporal-codec"

const (
	operationEncode   = "encode"
	operationDecode   = "decode"
	operationDownload = "download"
)

// RegisterRoutes exposes payload transformations under application authorization.
// External references have no verifiable tenant identity, so enabling storage
// requires deployment-wide site-admin access to the codec endpoint.
func RegisterRoutes(mux *authz.AuthorizedMux, compress bool, storage *converter.ExternalStorage) error {
	options := converter.PayloadHTTPHandlerOptions{PreStorageCodecs: []converter.PayloadCodec{newCodec(compress, sourceHTTP)}}
	scope := rbac.ScopeWorkflowView
	if storage != nil {
		options.ExternalStorage = *storage
		scope = rbac.ScopeSiteAdmin
	}
	handler, err := converter.NewPayloadHTTPHandler(options)
	if err != nil {
		return fmt.Errorf("create payload handler: %w", err)
	}
	guarded := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if storage != nil {
			if token.ClaimsFromContext(r.Context()) == nil {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if !authz.Enforced(mux.Authorizer()) {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		handler.ServeHTTP(w, r)
	})
	for _, operation := range []string{operationEncode, operationDecode, operationDownload} {
		mux.HandleScoped("POST "+EndpointPath+"/"+operation, scope, guarded)
	}
	return nil
}
