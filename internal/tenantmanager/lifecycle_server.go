// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package tenantmanager

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/tenantstore"
)

// LifecycleServer exposes operational tenant lifecycle actions.
type LifecycleServer struct {
	logger  *slog.Logger
	manager *TenantManager
}

// NewLifecycleServer creates the tenant lifecycle HTTP server.
func NewLifecycleServer(logger *slog.Logger, manager *TenantManager) *LifecycleServer {
	return &LifecycleServer{logger: logger, manager: manager}
}

// RegisterRoutes registers tenant lifecycle API routes on the authorized mux.
func (s *LifecycleServer) RegisterRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("POST /api/v1/tenant/{uuid}/deactivate", rbac.ScopeSiteAdmin, s.handleDeactivateTenant)
}

type deactivateTenantResponse struct {
	UUID   string `json:"uuid"`
	Status string `json:"status"`
}

func (s *LifecycleServer) handleDeactivateTenant(w http.ResponseWriter, r *http.Request) {
	tenantUUID, err := uuid.Parse(r.PathValue("uuid"))
	if err != nil {
		http.Error(w, "Invalid tenant UUID", http.StatusBadRequest)
		return
	}

	err = s.manager.DeactivateTenant(r.Context(), tenantUUID)
	if errors.Is(err, tenantstore.ErrTenantNotFound) {
		http.Error(w, "Tenant not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, tenantstore.ErrTenantStatusChanged) {
		http.Error(w, "Only active tenants can be deactivated", http.StatusConflict)
		return
	}
	if err != nil {
		s.logger.Error("failed to deactivate tenant", "error", err, "uuid", tenantUUID)
		http.Error(w, "Failed to deactivate tenant", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(deactivateTenantResponse{
		UUID:   tenantUUID.String(),
		Status: string(tenantstore.TenantStatusSuspended),
	})
}
