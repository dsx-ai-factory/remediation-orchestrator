// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package noderegistry

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/workflowexec"
)

type activities struct {
	tenantWorkflowExecutor *workflowexec.TenantExecutor
}

type (
	getPopulateNodeRegistryLastUpdateTimeArgs   struct{}
	getPopulateNodeRegistryLastUpdateTimeResult struct {
		LastUpdateTime time.Time
	}
)

// getPopulateNodeRegistryLastUpdateTime returns the CloseTime of the most recently completed workflow triggered by the
// populate_node_registry schedule. This checks the parent workflow started by the schedule, not any
// child workflows it may spawn (e.g. script-indexer-run).
func (a *activities) getPopulateNodeRegistryLastUpdateTime(ctx context.Context, _ getPopulateNodeRegistryLastUpdateTimeArgs) (*getPopulateNodeRegistryLastUpdateTimeResult, error) {
	logger := activity.GetLogger(ctx)

	scheduleID, err := a.tenantWorkflowExecutor.ResolveID(ctx, workflowexec.LogicalID(PopulateNodeRegistryScheduleID))
	if err != nil {
		return nil, fmt.Errorf("failed to resolve schedule ID `%s`: %w", PopulateNodeRegistryScheduleID, err)
	}

	lastUpdateTime, err := temporalutil.GetScheduleLastCompletedTime(ctx, activity.GetClient(ctx), scheduleID)
	if err != nil {
		var notFoundErr *serviceerror.NotFound
		if errors.As(err, &notFoundErr) {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("schedule `%s` not found", scheduleID),
				"ScheduleNotFound", err)
		}
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("failed to get last completed time for schedule `%s`", scheduleID),
			"DescribeScheduleFailed", err)
	}

	logger.Debug("determined last update time", "last_update_time", lastUpdateTime)
	return &getPopulateNodeRegistryLastUpdateTimeResult{LastUpdateTime: lastUpdateTime}, nil
}

type (
	pollUntilUpdatedAfterArgs struct {
		MinimumTime time.Time
	}
	pollUntilUpdatedAfterResult struct{}
)

func (a *activities) pollUntilUpdatedAfter(ctx context.Context, args pollUntilUpdatedAfterArgs) (*pollUntilUpdatedAfterResult, error) {
	result, err := a.getPopulateNodeRegistryLastUpdateTime(ctx, getPopulateNodeRegistryLastUpdateTimeArgs{})
	if err != nil {
		return nil, err
	}
	if !result.LastUpdateTime.After(args.MinimumTime) {
		return nil, fmt.Errorf("update not yet complete: last update time `%v` is not after minimum time `%v`", result.LastUpdateTime, args.MinimumTime)
	}
	return &pollUntilUpdatedAfterResult{}, nil
}
