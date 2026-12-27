// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/auth/authz"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/router"
)

// newAPITestMux binds m.logger into each route, so set it to the
// httpresponsetest.NewLogger logger first. Call it once per fixture: each
// registration starts an archive-cleanup goroutine that runs until the
// process exits.
func newAPITestMux(m *Module) *http.ServeMux {
	mux := http.NewServeMux()
	m.RegisterAuthorizedRoutes(authz.NewAuthorizedMux(router.WithRouteTags(mux), authz.NewAllowAllAuthorizer()))
	return mux
}
