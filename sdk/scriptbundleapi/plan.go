// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptbundleapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantapi"
)

// The cap covers encoding/json's sixfold escaping of valid script bytes such as
// '<' while bounding the bundle's 16 MiB of decoded script content.
const maxPlanRequestBytes = 128 << 20

// BundlePlanner is the read-only planning operation used by the HTTP handler.
type BundlePlanner interface {
	Plan(
		context.Context,
		scriptbundleplan.Target,
		scriptbundle.ScriptBundlePayload,
	) (*scriptbundleplan.Plan, error)
	PlanUpload(
		context.Context,
		scriptbundleplan.Target,
		scriptbundle.ScriptBundlePayload,
	) (*scriptbundleplan.Plan, error)
}

// BundleReleaseService deploys uploaded and edited bundles.
type BundleReleaseService interface {
	DeployEdit(
		context.Context,
		uuid.UUID,
		scriptbundle.ScriptBundlePayload,
		int64,
		scriptbundlerelease.Actor,
	) (scriptbundlerelease.Deployment, error)
	Deploy(
		context.Context,
		uuid.UUID,
		scriptbundle.ScriptBundlePayload,
		int64,
		scriptbundlerelease.Actor,
	) (scriptbundlerelease.Deployment, error)
}

// Server serves script bundle planning and deployment.
type Server struct {
	logger         *slog.Logger
	tenantResolver tenantapi.TenantResolver
	planner        BundlePlanner
	releaser       BundleReleaseService
	reader         BundleReader
	authorizer     authz.Authorizer
}

// NewServer returns a script bundle server.
func NewServer(
	logger *slog.Logger,
	tenantResolver tenantapi.TenantResolver,
	planner BundlePlanner,
	releaser BundleReleaseService,
	reader BundleReader,
	authorizer authz.Authorizer,
) *Server {
	if authorizer == nil {
		authorizer = authz.NewAllowAllAuthorizer()
	}
	return &Server{
		logger:         logger,
		tenantResolver: tenantResolver,
		planner:        planner,
		releaser:       releaser,
		reader:         reader,
		authorizer:     authorizer,
	}
}

// RegisterRoutes resolves and authorizes the path tenant for each operation.
func (s *Server) RegisterRoutes(mux router.ServeMux) {
	authorized := authz.NewAuthorizedMux(mux, s.authorizer)
	// Like onboarding's edit routes, these defer scope checks until the path
	// tenant is resolved. WithPathTenant authenticates and authorizes each request.
	authorized.HandlePublicFunc("GET /api/v1/tenant/{tenantID}/edit/bundle", tenantapi.WithPathTenant(s.logger, s.tenantResolver, s.authorizer, rbac.ScopeScriptRead, s.readBundle))
	authorized.HandlePublicFunc("PUT /api/v1/tenant/{tenantID}/edit/bundle", tenantapi.WithPathTenant(s.logger, s.tenantResolver, s.authorizer, rbac.ScopeScriptWrite, s.editBundle))
	mux.HandleFunc(
		"POST /api/v1/tenant/{tenantID}/bundle/plan",
		tenantapi.WithPathTenant(
			s.logger,
			s.tenantResolver,
			s.authorizer,
			rbac.ScopeScriptRead,
			s.plan,
		),
	)
	mux.HandleFunc(
		"PUT /api/v1/tenant/{tenantID}/bundle",
		tenantapi.WithPathTenant(
			s.logger,
			s.tenantResolver,
			s.authorizer,
			rbac.ScopeScriptWrite,
			s.deploy,
		),
	)
}

// plan is an HTTP handler/adapter that does not contain actual planning logic.
func (s *Server) plan(w http.ResponseWriter, r *http.Request, info *tenant.TenantInfo) {
	tenantID := r.PathValue("tenantID")
	var payload scriptbundle.ScriptBundlePayload
	if apiErr := tenantapi.DecodeJSONBody(w, r, maxPlanRequestBytes, &payload); apiErr != nil {
		tenantapi.WriteError(w, apiErr)
		return
	}
	plan, err := s.planner.PlanUpload(r.Context(), scriptbundleplan.Target{
		TenantUUID: info.Tenant.UUID,
		TenantID:   tenantID,
	}, payload)
	if err != nil {
		if writeServiceError(w, err) {
			s.logger.Error("failed to plan script bundle", "tenantID", tenantID, "error", err)
		}
		return
	}

	SetGenerationETag(w, plan.BaseGeneration)
	if err = tenantapi.WriteJSON(w, http.StatusOK, plan); err != nil {
		s.logger.Error("failed to write script bundle plan", "tenantID", tenantID, "error", err)
	}
}
