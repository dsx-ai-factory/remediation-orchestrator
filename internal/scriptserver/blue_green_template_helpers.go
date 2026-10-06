// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptserver

import (
	"context"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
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
