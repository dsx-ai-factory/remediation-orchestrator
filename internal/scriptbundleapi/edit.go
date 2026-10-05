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
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundleplan"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenant"
)

// BundleReader supplies visible contents and their generation from one snapshot.
type BundleReader interface {
	ReadBundlePayload(context.Context, uuid.UUID) (scriptbundle.ScriptBundlePayload, int64, error)
}

func (s *Server) readBundle(w http.ResponseWriter, r *http.Request, info *tenant.TenantInfo) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	payload, generation, err := s.reader.ReadBundlePayload(ctx, info.Tenant.UUID)
	if err != nil {
		s.writeEditError(w, r, err)
		return
	}
	SetGenerationETag(w, generation)
	if err = WriteJSON(w, http.StatusOK, payload); err != nil {
		s.logger.Error("failed to write script bundle snapshot", "tenantID", r.PathValue("tenantID"), "error", err)
	}
}

func (s *Server) editBundle(w http.ResponseWriter, r *http.Request, info *tenant.TenantInfo) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	r = r.WithContext(ctx)
	generation, apiErr := IfMatchGeneration(r)
	if apiErr != nil {
		WriteError(w, apiErr)
		return
	}
	var payload scriptbundle.ScriptBundlePayload
	if apiErr = DecodeJSONBody(w, r, maxPlanRequestBytes, &payload); apiErr != nil {
		WriteError(w, apiErr)
		return
	}
	plan, err := s.planner.Plan(ctx, scriptbundleplan.Target{
		TenantUUID: info.Tenant.UUID,
		TenantID:   r.PathValue("tenantID"),
	}, payload)
	if err != nil {
		s.writeEditError(w, r, err)
		return
	}
	if plan.BaseGeneration != generation {
		s.writeEditError(w, r, scriptbundlerelease.ErrStaleGeneration)
		return
	}
	if !plan.Valid {
		validationErrors := []error{scriptbundlerelease.ErrInvalidBundle}
		for _, diagnostic := range plan.Diagnostics {
			validationErrors = append(validationErrors, fmt.Errorf("%s: %s", diagnostic.Code, diagnostic.Message))
		}
		s.writeEditError(w, r, errors.Join(validationErrors...))
		return
	}
	activate := func(w http.ResponseWriter, r *http.Request) {
		deployment, err := s.releaser.DeployEdit(
			r.Context(), info.Tenant.UUID, payload, generation,
			scriptbundlerelease.Actor{Issuer: previewActorIssuer, Subject: router.UserFromRequest(r)},
		)
		if err != nil {
			s.writeEditError(w, r, err)
			return
		}
		s.writeDeployment(w, r.PathValue("tenantID"), deployment)
	}
	// A complete payload can remove scripts even though this is a PUT. The
	// generation check at activation keeps this authorization tied to the plan.
	if len(plan.Remove) > 0 {
		authz.RequireFunc(s.authorizer, rbac.ScopeScriptAdmin, activate)(w, r)
		return
	}
	activate(w, r)
}

func (s *Server) writeEditError(w http.ResponseWriter, r *http.Request, err error) {
	if writeServiceError(w, err) {
		s.logger.Error("failed to edit tenant scripts", "tenantID", r.PathValue("tenantID"), "error", err)
	}
}
