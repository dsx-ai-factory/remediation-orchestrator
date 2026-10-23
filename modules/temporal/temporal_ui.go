// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporal

import (
	"embed"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/rbac"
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
	mux.HandleFunc("GET /workflows/schedules", rbac.ScopeWorkflowView, tui.schedulesListHandler)
}
