// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporal

import (
	"embed"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/auth/rbac"
)

//go:embed templates
var templateFS embed.FS

// temporalUI provides a web interface to view Temporal workflows
type temporalUI struct {
	temporalUIBaseURL string
}

// newTemporalUI creates a new temporal UI handler
func newTemporalUI(temporalUIBaseURL string) *temporalUI {
	return &temporalUI{
		temporalUIBaseURL: temporalUIBaseURL,
	}
}

// registerRoutes registers HTTP endpoints for the temporal UI
func (tui *temporalUI) registerRoutes(mux *authz.AuthorizedMux) {
	mux.HandleFunc("GET /debug/schedules", rbac.ScopeWorkflowView, tui.schedulesListHandler)
}
