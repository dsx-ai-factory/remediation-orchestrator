// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptbundleapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/token"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

// The cap covers encoding/json's sixfold escaping of valid script bytes such as
// '<' while bounding the bundle's 16 MiB of decoded script content.
const maxPlanRequestBytes = 128 << 20

// TenantResolver resolves an active tenant from the request path.
type TenantResolver interface {
	ResolveTenant(context.Context, string) (*tenant.TenantInfo, error)
}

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
	tenantResolver TenantResolver
	planner        BundlePlanner
	releaser       BundleReleaseService
	reader         BundleReader
	authorizer     authz.Authorizer
}

// NewServer returns a script bundle server.
func NewServer(
	logger *slog.Logger,
	tenantResolver TenantResolver,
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
	// tenant is resolved. withPathTenant authenticates and authorizes each request.
	authorized.HandlePublicFunc("GET /api/v1/tenant/{tenantID}/edit/bundle", withPathTenant(s.logger, s.tenantResolver, s.authorizer, rbac.ScopeScriptRead, s.readBundle))
	authorized.HandlePublicFunc("PUT /api/v1/tenant/{tenantID}/edit/bundle", withPathTenant(s.logger, s.tenantResolver, s.authorizer, rbac.ScopeScriptWrite, s.editBundle))
	mux.HandleFunc(
		"POST /api/v1/tenant/{tenantID}/bundle/plan",
		withPathTenant(
			s.logger,
			s.tenantResolver,
			s.authorizer,
			rbac.ScopeScriptRead,
			s.plan,
		),
	)
	mux.HandleFunc(
		"PUT /api/v1/tenant/{tenantID}/bundle",
		withPathTenant(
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
	if apiErr := DecodeJSONBody(w, r, maxPlanRequestBytes, &payload); apiErr != nil {
		WriteError(w, apiErr)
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
	if err = WriteJSON(w, http.StatusOK, plan); err != nil {
		s.logger.Error("failed to write script bundle plan", "tenantID", tenantID, "error", err)
	}
}

type pathTenantHandler func(http.ResponseWriter, *http.Request, *tenant.TenantInfo)

func withPathTenant(
	logger *slog.Logger,
	resolver TenantResolver,
	authorizer authz.Authorizer,
	scope string,
	next pathTenantHandler,
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Reject an unauthenticated request before looking up a tenant. The
		// target tenant is needed for the later role check.
		if authorizer.IsEnforced() && token.ClaimsFromContext(r.Context()) == nil {
			authz.RequireFunc(authorizer, scope, func(http.ResponseWriter, *http.Request) {})(w, r)
			return
		}

		tenantID := r.PathValue("tenantID")
		info, err := resolver.ResolveTenant(r.Context(), tenantID)
		if err != nil {
			if errors.Is(err, tenantstore.ErrTenantNotFound) {
				WriteError(w, tenantNotFoundError())
				return
			}
			logger.Error("failed to resolve bundle tenant", "tenantID", tenantID, "error", err)
			WriteError(w, internalError())
			return
		}
		ctx := tenant.NewContext(r.Context(), &tenant.TenantContext{
			SelectedTenants: []uuid.UUID{info.Tenant.UUID},
			TenantInfos: map[uuid.UUID]*tenant.TenantInfo{
				info.Tenant.UUID: info,
			},
			TenantID: tenantID,
		})
		if authorizer.IsEnforced() {
			role := tenant.RoleMappingFromParsedConfig(info.ParsedConfig).
				ResolveRole(token.ClaimsFromContext(ctx))
			ctx = rbac.ContextWithRole(ctx, role)
		}
		authz.RequireFunc(authorizer, scope, func(w http.ResponseWriter, r *http.Request) {
			next(w, r, info)
		})(w, r.WithContext(ctx))
	}
}

func tenantNotFoundError() *APIError {
	return &APIError{
		Status:  http.StatusNotFound,
		Code:    ErrorCodeTenantNotFound,
		Message: "tenant was not found",
	}
}

func internalError() *APIError {
	return &APIError{
		Status:  http.StatusInternalServerError,
		Code:    ErrorCodeInternal,
		Message: "the request could not be completed",
	}
}
