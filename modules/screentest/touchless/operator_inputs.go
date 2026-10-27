// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// The operator-inputs wrapper: threshold overrides and dynamic-threshold
// launch stamps through the screentest module. Bucketing the scope-wide
// threshold-override read by phase happens here at the seam, so one read
// serves every phase a tick judges
package touchless

import (
	"fmt"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// pipelineOperatorInputs implements OperatorInputsCapability over the
// screentest module. It holds no pipeline identity: scope rides each call
type pipelineOperatorInputs struct {
	screentest screentestModule
}

var _ OperatorInputsCapability = (*pipelineOperatorInputs)(nil)

func newPipelineOperatorInputs(module screentestModule) *pipelineOperatorInputs {
	return &pipelineOperatorInputs{screentest: module}
}

func (t *pipelineOperatorInputs) ActiveThresholdOverrides(ctx workflow.Context, scope pipeline.ResolvedScope) (map[pipeline.PhaseType]map[string]thresholdOverride, error) {
	result, err := t.screentest.GetActivePipelineDomainThresholdOverrides(ctx, pipeline.GetActivePipelineDomainThresholdOverridesArgs{Scope: scope.Scope()})
	if err != nil {
		return nil, fmt.Errorf("read threshold overrides: %w", err)
	}
	if result == nil {
		return nil, fmt.Errorf("threshold-override read returned no result; refusing a producer bug")
	}
	byPhase := make(map[pipeline.PhaseType]map[string]thresholdOverride)
	for _, override := range result.Overrides {
		// the read's own contract is active-only rows (used_at and
		// invalidated_at both null), so an inactive row here is a broken seam
		if !override.Active() {
			return nil, fmt.Errorf("threshold-override read returned inactive override %d; refusing a producer bug", override.ID)
		}
		// dangling means the phase or scope level it was approved against no
		// longer matches the registry — an approval for a shape that no
		// longer exists must not still lower today's quorum
		if override.Dangling {
			continue
		}
		if override.DomainName == "" {
			return nil, fmt.Errorf("threshold override %d names no group; refusing a producer bug", override.ID)
		}
		if override.MinNodes < 1 {
			return nil, fmt.Errorf("threshold override %d approves %d nodes; refusing a producer bug", override.ID, override.MinNodes)
		}
		overrides := byPhase[override.Phase]
		if overrides == nil {
			overrides = map[string]thresholdOverride{}
			byPhase[override.Phase] = overrides
		}
		// the store's partial-unique index allows one active row per
		// group/phase; two here means the read and the store disagree
		if _, seen := overrides[override.DomainName]; seen {
			return nil, fmt.Errorf("threshold-override read returned group %s twice for phase %s; refusing a producer bug", override.DomainName, override.Phase)
		}
		overrides[override.DomainName] = thresholdOverride{ID: override.ID, MinNodes: override.MinNodes}
	}
	return byPhase, nil
}

func (t *pipelineOperatorInputs) ConsumeThresholdOverrides(ctx workflow.Context, scope pipeline.ResolvedScope, thresholdOverrideIDs []int64) error {
	if len(thresholdOverrideIDs) == 0 {
		return nil
	}
	if err := t.screentest.MarkPipelineDomainThresholdOverridesUsed(ctx, scope.Scope(), thresholdOverrideIDs); err != nil {
		return fmt.Errorf("consume %d threshold overrides: %w", len(thresholdOverrideIDs), err)
	}
	return nil
}

func (t *pipelineOperatorInputs) DynamicLaunchTags(ctx workflow.Context) ([]string, error) {
	tags, err := t.screentest.GetE2EDynamicThresholdLaunchTags(ctx)
	if err != nil {
		return nil, fmt.Errorf("read dynamic-threshold launch tags: %w", err)
	}
	return tags, nil
}
