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
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundle"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptbundlerelease"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

const previewActorIssuer = "maestro-preview"

// DeploymentResponse is returned after a Bundle deploy request.
type DeploymentResponse struct {
	Outcome    scriptbundlerelease.Outcome `json:"outcome"`
	TenantID   string                      `json:"tenant_id"`
	Generation int64                       `json:"generation"`
}

func (s *Server) deploy(w http.ResponseWriter, r *http.Request, info *tenant.TenantInfo) {
	baseGeneration, apiErr := IfMatchGeneration(r)
	if apiErr != nil {
		WriteError(w, apiErr)
		return
	}
	var payload scriptbundle.ScriptBundlePayload
	if apiErr = DecodeJSONBody(w, r, maxPlanRequestBytes, &payload); apiErr != nil {
		WriteError(w, apiErr)
		return
	}
	deploy := func(w http.ResponseWriter, r *http.Request) {
		deployment, err := s.releaser.Deploy(
			r.Context(),
			info.Tenant.UUID,
			payload,
			baseGeneration,
			scriptbundlerelease.Actor{
				Issuer:  previewActorIssuer,
				Subject: router.UserFromRequest(r),
			},
		)
		if err != nil {
			if writeServiceError(w, err) {
				s.logger.Error("failed to serve bundle release", "tenantID", r.PathValue("tenantID"), "error", err)
			}
			return
		}
		s.writeDeployment(w, r.PathValue("tenantID"), deployment)
	}
	// Uploads to this tenant can remove scripts the bundle omits.
	if info.ParsedConfig != nil && info.ParsedConfig.UploadsRemoveOmittedScripts {
		authz.RequireFunc(s.authorizer, rbac.ScopeScriptDelete, deploy)(w, r)
		return
	}
	deploy(w, r)
}

func (s *Server) writeDeployment(w http.ResponseWriter, tenantID string, deployment scriptbundlerelease.Deployment) {
	SetGenerationETag(w, deployment.Generation)
	response := DeploymentResponse{
		Outcome:    deployment.Outcome,
		TenantID:   tenantID,
		Generation: deployment.Generation,
	}
	if err := WriteJSON(w, http.StatusOK, response); err != nil {
		s.logger.Error("failed to write bundle deployment", "tenantID", tenantID, "error", err)
	}
}
