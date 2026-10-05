// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package moduleloader

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

type materializedViewDeclaration struct {
	TenantUUID string                             `json:"tenant_uuid"`
	TenantID   string                             `json:"tenant_id"`
	ModuleName string                             `json:"module_name"`
	Config     core.MaterializedViewManagerConfig `json:"config"`
}

func (d materializedViewDeclaration) source() string {
	return fmt.Sprintf("tenant %s (%s), module %s", d.TenantID, d.TenantUUID, d.ModuleName)
}

type (
	syncMaterializedViewSchedulesArgs struct {
		Configs []core.MaterializedViewManagerConfig `json:"configs"`
	}
	syncMaterializedViewSchedulesResult struct {
		Errors []string `json:"errors,omitempty"`
	}
)

func materializedViewDeclarations(
	moduleName string,
	mod scriptrt.Module,
	args updateModuleSchedulesArgs,
) []materializedViewDeclaration {
	provider, ok := mod.(core.MaterializedViewProvider)
	if !ok {
		return nil
	}

	configs := provider.MaterializedViewManagerConfigs()
	declarations := make([]materializedViewDeclaration, 0, len(configs))
	for _, config := range configs {
		declarations = append(declarations, materializedViewDeclaration{
			TenantUUID: args.TenantUUID,
			TenantID:   args.TenantID,
			ModuleName: moduleName,
			Config:     config,
		})
	}
	return declarations
}

func aggregateMaterializedViewDeclarations(
	declarations []materializedViewDeclaration,
) ([]core.MaterializedViewManagerConfig, int, []string) {
	sortedDeclarations := append([]materializedViewDeclaration(nil), declarations...)
	sort.Slice(sortedDeclarations, func(i, j int) bool {
		if sortedDeclarations[i].Config.Name != sortedDeclarations[j].Config.Name {
			return sortedDeclarations[i].Config.Name < sortedDeclarations[j].Config.Name
		}
		if sortedDeclarations[i].source() != sortedDeclarations[j].source() {
			return sortedDeclarations[i].source() < sortedDeclarations[j].source()
		}
		if sortedDeclarations[i].Config.RefreshInterval != sortedDeclarations[j].Config.RefreshInterval {
			return sortedDeclarations[i].Config.RefreshInterval < sortedDeclarations[j].Config.RefreshInterval
		}
		return !sortedDeclarations[i].Config.HasUniqueIndex && sortedDeclarations[j].Config.HasUniqueIndex
	})

	configs := make([]core.MaterializedViewManagerConfig, 0, len(sortedDeclarations))
	var errs []string
	desiredCount := 0
	for start := 0; start < len(sortedDeclarations); {
		end := start + 1
		for end < len(sortedDeclarations) &&
			sortedDeclarations[end].Config.Name == sortedDeclarations[start].Config.Name {
			end++
		}
		group := sortedDeclarations[start:end]
		start = end
		name := group[0].Config.Name
		desiredCount++
		config := group[0].Config
		conflicting := false
		for _, declaration := range group[1:] {
			if declaration.Config != config {
				conflicting = true
				break
			}
		}
		if conflicting {
			var descriptions []string
			for _, declaration := range group {
				descriptions = append(descriptions, fmt.Sprintf(
					"%s declares interval %s and has_unique_index=%t",
					declaration.source(),
					declaration.Config.RefreshInterval,
					declaration.Config.HasUniqueIndex,
				))
			}
			errs = append(errs, fmt.Sprintf(
				"materialized view %q has conflicting declarations: %s",
				name,
				strings.Join(descriptions, "; "),
			))
			continue
		}
		configs = append(configs, config)
	}

	return configs, desiredCount, errs
}

func (a *moduleScheduleSyncActivities) syncMaterializedViewSchedules(
	ctx context.Context,
	args syncMaterializedViewSchedulesArgs,
) (*syncMaterializedViewSchedulesResult, error) {
	if a.materializedViewManager == nil {
		if len(args.Configs) == 0 {
			return &syncMaterializedViewSchedulesResult{}, nil
		}
		return nil, fmt.Errorf("materialized view manager is not configured")
	}

	result := &syncMaterializedViewSchedulesResult{}
	for _, config := range args.Configs {
		if err := a.materializedViewManager.EnsureRefreshSchedule(ctx, config); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf(
				"couldn't create or update materialized view refresh schedule %q: %v",
				config.Name,
				err,
			))
		}
	}
	return result, nil
}
