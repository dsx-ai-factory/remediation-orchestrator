// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

// handleScreenTestCompare serves the config comparison page shell. The React
// entry fetches the available (hw, sw) pairs and per-config aggregates
// client-side (available-configs + compare endpoints), so the server renders
// only the mount point.
func (m *Module) handleScreenTestCompare(w http.ResponseWriter, r *http.Request) {
	htmlutil.RenderTemplate(r.Context(), templateFS, "templates/screen_test_compare.html", w, htmlutil.MapPage{
		"Title":           "Config Comparison",
		"PageDescription": "Compare hardware/software configurations",
	})
}
