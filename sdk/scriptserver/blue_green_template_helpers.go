// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package scriptserver

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/store"
)

// scriptsToTemplateVersions converts scripts to versions with blue-green metadata
func scriptsToTemplateVersions(ctx context.Context, st store.Store, scripts []*scriptrt.Script) ([]templateScript, error) {
	var result []templateScript

	for _, script := range scripts {
		version := templateScript{
			ID:             script.ID,
			Name:           script.Name,
			CreatedAt:      script.CreatedAt,
			CreatedBy:      script.CreatedBy,
			ContentsSHA256: script.ContentsSHA256,
			Tags:           script.Tags,
		}

		// Get blue-green config if exists
		config, _ := st.GetScriptVersionConfig(ctx, script.ID)
		if config != nil {
			version.Designation = string(config.Designation)
			version.TrafficPercentage = config.TrafficPercentage
		}

		// Get active workflow count
		activeCount, _ := st.GetActiveWorkflowCountForScript(ctx, script.ID)
		version.ActiveWorkflowCount = activeCount

		result = append(result, version)
	}

	return result, nil
}
