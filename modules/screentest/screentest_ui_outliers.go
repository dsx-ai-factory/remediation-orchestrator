// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"net/http"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/htmlutil"
)

func (m *Module) handleScreenTestOutliers(w http.ResponseWriter, r *http.Request) {
	data := htmlutil.MapPage{
		"Title": "Outlier Dashboard",
	}
	htmlutil.RenderTemplate(r.Context(), templateFS, "templates/outlier_dashboard.html", w, data)
}
