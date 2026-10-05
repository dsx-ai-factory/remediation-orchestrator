// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
)

// IsScheduleNotFound reports whether err means a Temporal schedule is absent.
func IsScheduleNotFound(err error) bool {
	if err == nil {
		return false
	}

	var notFoundErr *serviceerror.NotFound
	return errors.As(err, &notFoundErr)
}

// DeleteSchedule deletes a schedule.
func DeleteSchedule(ctx context.Context, c client.Client, scheduleID string) error {
	return c.ScheduleClient().GetHandle(ctx, scheduleID).Delete(ctx)
}

// GetSchedule gets a schedule, first checking if it exists. An error is returned
// if the schedule does not exist.
func GetSchedule(ctx context.Context, c client.Client, scheduleID string) (client.ScheduleHandle, error) {
	h := c.ScheduleClient().GetHandle(ctx, scheduleID)

	if _, err := h.Describe(ctx); err != nil {
		if IsScheduleNotFound(err) {
			return nil, fmt.Errorf("schedule %s does not exist: %w", scheduleID, err)
		}
		return nil, fmt.Errorf("failed to describe schedule %s: %w", scheduleID, err)
	}

	return h, nil
}

// PauseSchedule pauses a schedule.
func PauseSchedule(ctx context.Context, c client.Client, scheduleID string) error {
	h, err := GetSchedule(ctx, c, scheduleID)
	if err != nil {
		return fmt.Errorf("failed to get schedule %s: %w", scheduleID, err)
	}

	if err := h.Pause(ctx, client.SchedulePauseOptions{
		Note: "Paused via Maestro",
	}); err != nil {
		return fmt.Errorf("failed to pause schedule %s: %w", scheduleID, err)
	}

	return nil
}

// GetScheduleLastCompletedTime returns the CloseTime of the most recently completed workflow
// triggered by the given schedule. Returns an error if the schedule has never completed a run
// (e.g. brand new cluster).
func GetScheduleLastCompletedTime(ctx context.Context, c client.Client, scheduleID string) (time.Time, error) {
	if scheduleID == "" {
		return time.Time{}, fmt.Errorf("schedule ID is required")
	}
	handle := c.ScheduleClient().GetHandle(ctx, scheduleID)
	desc, err := handle.Describe(ctx)
	if err != nil {
		return time.Time{}, fmt.Errorf("failed to describe schedule `%s`: %w", scheduleID, err)
	}

	// RecentActions is sorted from older to newer, so we iterate in reverse to break early.
	for i := len(desc.Info.RecentActions) - 1; i >= 0; i-- {
		action := desc.Info.RecentActions[i]
		if action.StartWorkflowResult == nil {
			continue
		}
		workflowID := action.StartWorkflowResult.WorkflowID
		runID := action.StartWorkflowResult.FirstExecutionRunID

		wfDesc, wfErr := c.DescribeWorkflowExecution(ctx, workflowID, runID)
		if wfErr != nil {
			var notFoundErr *serviceerror.NotFound
			if errors.As(wfErr, &notFoundErr) {
				continue
			}
			return time.Time{}, fmt.Errorf("failed to describe workflow %s/%s: %w", workflowID, runID, wfErr)
		}

		if wfDesc.WorkflowExecutionInfo.Status != enums.WORKFLOW_EXECUTION_STATUS_COMPLETED {
			continue
		}

		if wfDesc.WorkflowExecutionInfo.CloseTime != nil {
			return wfDesc.WorkflowExecutionInfo.CloseTime.AsTime(), nil
		}
	}

	return time.Time{}, fmt.Errorf("schedule `%s` has no completed workflow runs", scheduleID)
}

// UnpauseSchedule unpauses a schedule.
func UnpauseSchedule(ctx context.Context, c client.Client, scheduleID string) error {
	h, err := GetSchedule(ctx, c, scheduleID)
	if err != nil {
		return fmt.Errorf("failed to get schedule %s: %w", scheduleID, err)
	}

	if err := h.Unpause(ctx, client.ScheduleUnpauseOptions{
		Note: "Unpaused via Maestro",
	}); err != nil {
		return fmt.Errorf("failed to unpause schedule %s: %w", scheduleID, err)
	}

	return nil
}
