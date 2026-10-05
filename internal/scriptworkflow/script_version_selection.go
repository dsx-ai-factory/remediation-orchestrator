// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/store"
)

// selectScriptVersionArgs contains arguments for selecting a script version
type selectScriptVersionArgs struct {
	ScriptName string
}

// selectScriptVersionResult contains the selected script and metadata
type selectScriptVersionResult struct {
	Script      *scriptrt.Script
	Designation store.ScriptVersionDesignation
	Reason      string
}

// selectScriptVersion contains the core logic for selecting the appropriate script version (stable or latest) based on blue-green configuration.
func (swa *scriptWorkflowActivities) selectScriptVersion(ctx context.Context, args selectScriptVersionArgs) (*selectScriptVersionResult, error) {
	// Get stable and latest versions
	stable, latest, err := swa.store.GetStableAndLatestVersions(ctx, args.ScriptName)
	if err != nil {
		return nil, fmt.Errorf("failed to get stable and latest versions: %w", err)
	}

	// If no stable version, fall back to latest script
	if stable == nil {
		script, fallbackErr := swa.store.GetLatestVersionOfScript(ctx, args.ScriptName)
		if fallbackErr != nil {
			return nil, fmt.Errorf("failed to get latest version: %w", fallbackErr)
		}
		return &selectScriptVersionResult{Script: script, Designation: store.ScriptVersionDesignationLatest, Reason: "no stable version found"}, nil
	}

	// If no latest configured or percentage is 0, use stable
	if latest == nil || latest.Config.TrafficPercentage == 0 {
		return &selectScriptVersionResult{Script: stable.Script, Designation: store.ScriptVersionDesignationStable, Reason: "no latest version configured or percentage is 0"}, nil
	}

	// If latest is 100%, always use latest — distribution-based routing would
	// incorrectly route to stable whenever currentLatestPercentage == 100 (100 < 100 is false).
	if latest.Config.TrafficPercentage == 100 {
		return &selectScriptVersionResult{Script: latest.Script, Designation: store.ScriptVersionDesignationLatest, Reason: "latest configured at 100%"}, nil
	}

	// Distribution-based routing: maintain target percentage across recent workflows
	shouldRouteToLatestResult, err := swa.shouldRouteToLatestScript(ctx, shouldRouteToLatestArgs{
		ScriptName:       args.ScriptName,
		StableScriptID:   stable.Script.ID,
		LatestScriptID:   latest.Script.ID,
		TargetPercentage: latest.Config.TrafficPercentage,
		LookbackWindow:   100,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to determine if latest script should be used: %w", err)
	}
	if shouldRouteToLatestResult.ShouldUseLatest {
		return &selectScriptVersionResult{Script: latest.Script, Designation: store.ScriptVersionDesignationLatest, Reason: shouldRouteToLatestResult.Reason}, nil
	}

	return &selectScriptVersionResult{Script: stable.Script, Designation: store.ScriptVersionDesignationStable, Reason: shouldRouteToLatestResult.Reason}, nil
}

// shouldRouteToLatestArgs contains arguments for determining if a workflow should route to latest script version.
type shouldRouteToLatestArgs struct {
	ScriptName       string
	StableScriptID   uuid.UUID
	LatestScriptID   uuid.UUID
	TargetPercentage int
	LookbackWindow   int // Number of recent workflows to consider
}

type shouldRouteToLatestResult struct {
	ShouldUseLatest bool
	Reason          string
}

// shouldRouteToLatestScript determines if a workflow should route to latest script version
// based on recent workflow execution distribution to maintain target percentage
func (swa *scriptWorkflowActivities) shouldRouteToLatestScript(ctx context.Context, args shouldRouteToLatestArgs) (*shouldRouteToLatestResult, error) {
	// Query recent workflow distribution (last 100 workflows)
	stableCount, latestCount, err := swa.store.GetRecentWorkflowDistribution(ctx, args.ScriptName, args.StableScriptID, args.LatestScriptID, args.LookbackWindow)
	if err != nil {
		return nil, fmt.Errorf("failed to get workflow distribution: %w", err)
	}

	totalCount := stableCount + latestCount

	// If no recent workflows, route to latest to start building distribution
	// This ensures we get data for both versions
	if totalCount == 0 {
		return &shouldRouteToLatestResult{ShouldUseLatest: true, Reason: "no recent workflows"}, nil
	}

	// Calculate current latest percentage
	currentLatestPercentage := (latestCount * 100) / totalCount

	// Route to latest if we're below target (to increase latest %),
	// route to stable if we're at or above target
	return &shouldRouteToLatestResult{ShouldUseLatest: currentLatestPercentage < args.TargetPercentage, Reason: fmt.Sprintf("current latest percentage is %d, target is %d", currentLatestPercentage, args.TargetPercentage)}, nil
}
