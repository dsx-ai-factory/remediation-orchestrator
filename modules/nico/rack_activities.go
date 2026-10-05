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
	"errors"
	"fmt"
	"net/http"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

const (
	nicoAPIErrorType         = "NICoAPIError"
	nicoTaskPendingErrorType = "NICoTaskPending"
	// NICo may have started the work; check before resubmitting.
	nicoSubmissionUnconfirmedErrorType = "NICoSubmissionUnconfirmed"
)

// --- reads ---

func (a *activities) ListRacksActivity(ctx context.Context, args ListRacksArgs) (*ListRacksResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	racks, err := entry.client.ListRacks(ctx, args)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	if racks == nil {
		racks = []*Rack{}
	}
	activity.GetLogger(ctx).Info("nico.list_racks: ok",
		"cluster", entry.cluster, "site_id", args.SiteID, "count", len(racks))
	return &ListRacksResult{Racks: racks}, nil
}

func (a *activities) GetRackActivity(ctx context.Context, args GetRackArgs) (*GetRackResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	rack, err := entry.client.GetRack(ctx, args.RackID, args.SiteID, args.IncludeComponents)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.get_rack: ok", "cluster", entry.cluster, "rack_id", args.RackID)
	return &GetRackResult{Rack: rack}, nil
}

func (a *activities) ValidateRacksActivity(ctx context.Context, args ValidateRacksArgs) (*ValidateRacksResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	validation, err := entry.client.ValidateRacks(ctx, args)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.validate_racks: ok",
		"cluster", entry.cluster, "site_id", args.SiteID, "total_diffs", validation.TotalDiffs)
	return &ValidateRacksResult{Validation: validation}, nil
}

func (a *activities) ValidateRackActivity(ctx context.Context, args ValidateRackArgs) (*ValidateRackResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	validation, err := entry.client.ValidateRack(ctx, args.RackID, args.SiteID)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.validate_rack: ok",
		"cluster", entry.cluster, "rack_id", args.RackID, "total_diffs", validation.TotalDiffs)
	return &ValidateRackResult{Validation: validation}, nil
}

// --- task-creating operations ---

func (a *activities) FirmwareUpdateRackActivity(ctx context.Context, args FirmwareUpdateRackArgs) (*FirmwareUpdateRackResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskID, err := entry.client.FirmwareUpdateRack(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.firmware_update_rack: error",
			"cluster", entry.cluster, "rack_id", args.RackID, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	activity.GetLogger(ctx).Info("nico.firmware_update_rack: accepted",
		"cluster", entry.cluster, "rack_id", args.RackID, "task_id", taskID)
	return &FirmwareUpdateRackResult{TaskID: taskID}, nil
}

func (a *activities) FirmwareUpdateRacksActivity(ctx context.Context, args FirmwareUpdateRacksArgs) (*FirmwareUpdateRacksResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskIDs, err := entry.client.FirmwareUpdateRacks(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.firmware_update_racks: error",
			"cluster", entry.cluster, "racks", args.RackNames, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	if taskIDs == nil {
		taskIDs = []string{}
	}
	activity.GetLogger(ctx).Info("nico.firmware_update_racks: accepted",
		"cluster", entry.cluster, "racks", args.RackNames, "task_count", len(taskIDs))
	return &FirmwareUpdateRacksResult{TaskIDs: taskIDs}, nil
}

func (a *activities) PowerControlRackActivity(ctx context.Context, args PowerControlRackArgs) (*PowerControlRackResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskID, err := entry.client.PowerControlRack(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.power_cycle_rack: error",
			"cluster", entry.cluster, "rack_id", args.RackID, "state", args.State, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	activity.GetLogger(ctx).Info("nico.power_cycle_rack: accepted",
		"cluster", entry.cluster, "rack_id", args.RackID, "state", args.State, "task_id", taskID)
	return &PowerControlRackResult{TaskID: taskID}, nil
}

func (a *activities) PowerControlRacksActivity(ctx context.Context, args PowerControlRacksArgs) (*PowerControlRacksResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	taskIDs, err := entry.client.PowerControlRacks(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.power_cycle_racks: error",
			"cluster", entry.cluster, "racks", args.RackNames, "state", args.State, "error", err.Error())
		return nil, classifySubmissionError(err)
	}
	if taskIDs == nil {
		taskIDs = []string{}
	}
	activity.GetLogger(ctx).Info("nico.power_cycle_racks: accepted",
		"cluster", entry.cluster, "racks", args.RackNames, "state", args.State, "task_count", len(taskIDs))
	return &PowerControlRacksResult{TaskIDs: taskIDs}, nil
}

// --- task tracking ---

// ListRackTasksActivity retrieves one rack task page through the client selected
// by DataHall and normalizes a null task collection to an empty list.
func (a *activities) ListRackTasksActivity(ctx context.Context, args ListRackTasksArgs) (*ListRackTasksResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	tasks, err := entry.client.ListRackTasks(ctx, args)
	if err != nil {
		return nil, classifyNICoActivityError(err)
	}
	if tasks == nil {
		tasks = []*Task{}
	}
	activity.GetLogger(ctx).Info("nico.list_rack_tasks: ok",
		"cluster", entry.cluster, "rack_id", args.RackID, "count", len(tasks))
	return &ListRackTasksResult{Tasks: tasks}, nil
}

func (a *activities) GetTaskActivity(ctx context.Context, args GetTaskArgs) (*GetTaskResult, error) {
	task, err := a.getTask(ctx, args)
	if err != nil {
		return nil, err
	}
	return &GetTaskResult{Task: task}, nil
}

// WaitForTaskActivity performs one task lookup per activity attempt. A
// non-terminal task returns a dedicated retryable error so Temporal supplies
// the durable polling interval. Every terminal status is a successful result;
// callers decide how to handle Failed and Terminated tasks.
func (a *activities) WaitForTaskActivity(ctx context.Context, args GetTaskArgs) (*WaitForTaskResult, error) {
	task, err := a.getTask(ctx, args)
	if err != nil {
		return nil, err
	}
	if isTerminalTaskStatus(task.Status) {
		return &WaitForTaskResult{Task: task}, nil
	}
	return nil, temporal.NewApplicationError(
		fmt.Sprintf("NICo task %s is %s; waiting for a terminal status", task.ID, task.Status),
		nicoTaskPendingErrorType,
	)
}

func (a *activities) getTask(ctx context.Context, args GetTaskArgs) (*Task, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}
	if args.TaskID == "" {
		return nil, nonRetryableNICoError(fmt.Errorf("task id is required"))
	}

	task, err := entry.client.GetTask(ctx, args.TaskID, args.SiteID)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.get_task: error",
			"cluster", entry.cluster, "task_id", args.TaskID, "error", err.Error())
		return nil, classifyNICoActivityError(err)
	}
	activity.GetLogger(ctx).Info("nico.get_task: ok",
		"cluster", entry.cluster, "task_id", args.TaskID, "status", task.Status)
	return task, nil
}

// classifyNICoActivityError is intentionally a pure classification of the
// current activity attempt's observed error. It must not consult live module
// configuration or make routing decisions.
func classifyNICoActivityError(err error) error {
	var responseErr *httpResponseError
	if errors.As(err, &responseErr) {
		if responseErr.statusCode == http.StatusRequestTimeout ||
			responseErr.statusCode == http.StatusTooEarly ||
			responseErr.statusCode == http.StatusTooManyRequests ||
			responseErr.statusCode >= http.StatusInternalServerError {
			return err
		}
		return nonRetryableNICoError(err)
	}
	// doJSON returns a dedicated type for the statuses it recognises, so those
	// never reach the httpResponseError branch above and have to be matched
	// here.
	if errors.As(err, new(*notFoundError)) ||
		errors.As(err, new(*unauthorizedError)) ||
		errors.As(err, new(*forbiddenError)) ||
		errors.As(err, new(*conflictError)) ||
		errors.As(err, new(*acceptedResponseError)) ||
		errors.As(err, new(*definitiveResponseError)) {
		return nonRetryableNICoError(err)
	}
	// Transport errors are intentionally retryable because the request may
	// have reached NICo before the connection failed.
	return err
}

// validateSiteID is the argument check every site-scoped NICo call shares.
// The site is a NICo request parameter, never a connection selector.
func validateSiteID(siteID string) error {
	if siteID == "" {
		return fmt.Errorf("site_id is required")
	}
	return nil
}

// routeSite validates the caller's site as an independent argument, then
// selects the connection exactly like every other routed activity and checks
// it carries a REST client. The site is forwarded verbatim; NICo decides
// whether that connection serves it.
func (a *activities) routeSite(dataHall, siteID string) (*dataHallEntry, error) {
	if err := validateSiteID(siteID); err != nil {
		return nil, nonRetryableNICoError(err)
	}
	entry, err := a.routeEntry(dataHall)
	if err != nil {
		return nil, err
	}
	if _, err := entry.Client(); err != nil {
		return nil, err
	}
	return entry, nil
}

func nonRetryableNICoError(err error) error {
	return temporal.NewNonRetryableApplicationError(err.Error(), nicoAPIErrorType, err)
}

// classifySubmissionError classifies failures from calls that start work in
// NICo. There is no idempotency key, so a request NICo may have received is
// final rather than retried; only a refusal or a failure before sending retries.
func classifySubmissionError(err error) error {
	var notSubmitted *notSubmittedError
	if errors.As(err, &notSubmitted) {
		return err
	}

	var responseErr *httpResponseError
	if errors.As(err, &responseErr) {
		switch responseErr.statusCode {
		case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
			// A refusal proves nothing started.
			return err
		}
	}
	if errors.As(err, new(*acceptedResponseError)) {
		return acceptedSubmissionError(err)
	}
	classified := classifyNICoActivityError(err)
	var appErr *temporal.ApplicationError
	if errors.As(classified, &appErr) && appErr.NonRetryable() {
		return classified
	}
	return unconfirmedSubmissionError(err)
}

func acceptedSubmissionError(err error) error {
	return temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("%v; NICo answered with a successful response, so the work exists, but Maestro could not recover its identifier. "+
			"This was not retried: check for work matching this request before submitting it again.", err),
		nicoSubmissionUnconfirmedErrorType, err,
	)
}

func unconfirmedSubmissionError(err error) error {
	return temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("%v; NICo did not confirm the outcome, so this was not retried. "+
			"The operation may already be running: check for a task matching this request before submitting it again.", err),
		nicoSubmissionUnconfirmedErrorType, err,
	)
}
