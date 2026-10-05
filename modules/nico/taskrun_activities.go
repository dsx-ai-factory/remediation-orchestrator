// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

func (a *activities) ListTaskRunsActivity(ctx context.Context, args ListTaskRunsArgs) (*ListTaskRunsResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}

	runs, err := entry.client.ListTaskRuns(ctx, args)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	if runs == nil {
		runs = []*TaskRun{}
	}
	activity.GetLogger(ctx).Info("nico.list_task_runs: ok",
		"cluster", entry.cluster, "site_id", args.SiteID, "count", len(runs))
	return &ListTaskRunsResult{TaskRuns: runs}, nil
}

func (a *activities) GetTaskRunActivity(ctx context.Context, args GetTaskRunArgs) (*GetTaskRunResult, error) {
	run, err := a.getTaskRun(ctx, args)
	if err != nil {
		return nil, err
	}
	return &GetTaskRunResult{TaskRun: run}, nil
}

// CreateTaskRunActivity is the only task-run call treated as a submission.
// Pause, resume and cancel converge on a state; advance is retried too, guarded
// by expected_phase_index when the caller sets it.
func (a *activities) CreateTaskRunActivity(ctx context.Context, args CreateTaskRunArgs) (*CreateTaskRunResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	run, err := entry.client.CreateTaskRun(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.create_task_run: error",
			"cluster", entry.cluster, "name", args.Name, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	activity.GetLogger(ctx).Info("nico.create_task_run: created",
		"cluster", entry.cluster, "name", args.Name, "run_id", run.ID, "status", run.Status)
	return &CreateTaskRunResult{TaskRun: run}, nil
}

func (a *activities) PauseTaskRunActivity(ctx context.Context, args TaskRunRefArgs) (*PauseTaskRunResult, error) {
	run, err := a.taskRunTransitionBySite(ctx, "pause_task_run", args, (*client).PauseTaskRun)
	if err != nil {
		return nil, err
	}
	return &PauseTaskRunResult{TaskRun: run}, nil
}

func (a *activities) ResumeTaskRunActivity(ctx context.Context, args TaskRunRefArgs) (*ResumeTaskRunResult, error) {
	run, err := a.taskRunTransitionBySite(ctx, "resume_task_run", args, (*client).ResumeTaskRun)
	if err != nil {
		return nil, err
	}
	return &ResumeTaskRunResult{TaskRun: run}, nil
}

func (a *activities) AdvanceTaskRunActivity(ctx context.Context, args TaskRunRefArgs) (*AdvanceTaskRunResult, error) {
	run, err := a.taskRunTransitionBySite(ctx, "advance_task_run", args, (*client).AdvanceTaskRun)
	if err != nil {
		return nil, err
	}
	return &AdvanceTaskRunResult{TaskRun: run}, nil
}

func (a *activities) CancelTaskRunActivity(ctx context.Context, args TaskRunRefArgs) (*CancelTaskRunResult, error) {
	run, err := a.taskRunTransitionBySite(ctx, "cancel_task_run", args, (*client).CancelTaskRun)
	if err != nil {
		return nil, err
	}
	return &CancelTaskRunResult{TaskRun: run}, nil
}

// WaitForTaskRunActivity performs one lookup per attempt, returning a dedicated
// retryable error while the run is still moving so Temporal supplies the
// durable polling interval.
//
// A paused run is returned rather than waited on: pausing is a state only an
// operator or a phase gate clears, so continuing to poll would block until
// timeout. Callers inspect .status and .status_reason to decide between
// resume_task_run and advance_task_run.
func (a *activities) WaitForTaskRunActivity(ctx context.Context, args WaitForTaskRunArgs) (*WaitForTaskRunResult, error) {
	// Polling reads only status; never request stats.
	run, err := a.getTaskRun(ctx, GetTaskRunArgs{DataHall: args.DataHall, RunID: args.RunID, SiteID: args.SiteID})
	if err != nil {
		return nil, err
	}
	if isTerminalTaskRunStatus(run.Status) || run.Status == TaskRunStatusPaused {
		return &WaitForTaskRunResult{TaskRun: run}, nil
	}
	return nil, temporal.NewApplicationError(
		fmt.Sprintf("NICo task run %s is %s; waiting for a terminal or paused status", run.ID, run.Status),
		nicoTaskPendingErrorType,
	)
}

func (a *activities) getTaskRun(ctx context.Context, args GetTaskRunArgs) (*TaskRun, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	if args.RunID == "" {
		return nil, nonRetryableNICoError(fmt.Errorf("task run id is required"))
	}

	run, err := entry.client.GetTaskRun(ctx, args.RunID, args.SiteID, args.IncludeStats)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.get_task_run: error",
			"cluster", entry.cluster, "run_id", args.RunID, "error", err.Error())
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.get_task_run: ok",
		"cluster", entry.cluster, "run_id", args.RunID, "status", run.Status)
	return run, nil
}

func (a *activities) taskRunTransitionBySite(
	ctx context.Context, operation string, args TaskRunRefArgs,
	call func(*client, context.Context, TaskRunRefArgs) (*TaskRun, error),
) (*TaskRun, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	run, err := call(entry.client, ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico."+operation+": error",
			"cluster", entry.cluster, "run_id", args.RunID, "error", err.Error())
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico."+operation+": accepted",
		"cluster", entry.cluster, "run_id", args.RunID, "status", run.Status)
	return run, nil
}
