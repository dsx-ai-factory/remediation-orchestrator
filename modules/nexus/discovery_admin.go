// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantapi"
)

type discoveryAdmin struct{ logger *slog.Logger }

var errFlushNotFound = errors.New("Nexus discovery flush was not found")

func (a *discoveryAdmin) Flush(ctx context.Context, id uuid.UUID) (nexusdiscovery.FlushStatus, error) {
	tc := temporalutil.ClientFromContext(ctx)
	if err := tc.SignalWorkflow(ctx, DiscoveryWorkflowID, "", discoveryFlush, id.String()); err != nil {
		return nexusdiscovery.FlushStatus{}, err
	}
	// Signal acceptance and application are distinct. Confirm the workflow's
	// recorded receipt before reporting that the cache was invalidated.
	return a.Status(ctx, id)
}

func (a *discoveryAdmin) Status(ctx context.Context, id uuid.UUID) (nexusdiscovery.FlushStatus, error) {
	out, err := queryDiscovery(ctx, temporalutil.ClientFromContext(ctx), discoveryQuery{RequestID: id.String()})
	if err != nil {
		return nexusdiscovery.FlushStatus{}, err
	}
	if out.Generation == 0 {
		return nexusdiscovery.FlushStatus{}, errFlushNotFound
	}
	return nexusdiscovery.FlushStatus{RequestID: id.String(), Generation: out.Generation}, nil
}

// RegisterRoutes installs the deployment-wide administrative command and status
// endpoint. Neither tenant administration nor ordinary REPL write access suffices.
func (a *discoveryAdmin) RegisterRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("POST /api/v1/nexus/discovery/flush", rbac.ScopeSiteAdmin, func(w http.ResponseWriter, r *http.Request) {
		var request nexusdiscovery.FlushRequest
		if apiErr := tenantapi.DecodeJSONBody(w, r, 4096, &request); apiErr != nil {
			tenantapi.WriteError(w, apiErr)
			return
		}
		id, err := uuid.Parse(request.RequestID)
		if err != nil || id == uuid.Nil {
			tenantapi.WriteError(w, &tenantapi.APIError{Status: http.StatusBadRequest, Code: "invalid_request_id", Message: "request_id must be a nonzero UUID"})
			return
		}
		status, err := a.Flush(r.Context(), id)
		a.writeStatus(w, r, http.StatusAccepted, status, err)
	})
	mux.HandleFunc("GET /api/v1/nexus/discovery/flushes/{requestID}", rbac.ScopeSiteAdmin, func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(r.PathValue("requestID"))
		if err != nil || id == uuid.Nil {
			tenantapi.WriteError(w, &tenantapi.APIError{Status: http.StatusBadRequest, Code: "invalid_request_id", Message: "request ID must be a nonzero UUID"})
			return
		}
		status, err := a.Status(r.Context(), id)
		a.writeStatus(w, r, http.StatusOK, status, err)
	})
}

func (a *discoveryAdmin) writeStatus(w http.ResponseWriter, r *http.Request, code int, status nexusdiscovery.FlushStatus, err error) {
	if errors.Is(err, errFlushNotFound) {
		tenantapi.WriteError(w, &tenantapi.APIError{Status: http.StatusNotFound, Code: "flush_not_found", Message: "Nexus discovery flush request was not found"})
		return
	}
	if err != nil {
		a.logger.ErrorContext(r.Context(), "Nexus discovery administrative command", "error", err)
		tenantapi.WriteError(w, &tenantapi.APIError{Status: http.StatusInternalServerError, Code: "discovery_admin_error", Message: "Nexus discovery command failed"})
		return
	}
	if err := tenantapi.WriteJSON(w, code, status); err != nil {
		a.logger.ErrorContext(r.Context(), "write Nexus discovery response", "error", err)
	}
}
