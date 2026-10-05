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
	"fmt"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

const (
	defaultTaskWaitTimeout  = 2 * time.Hour
	defaultTaskPollInterval = time.Minute
)

func (m *Module) registerRackActivities(w worker.Worker, moduleName string) {
	m.listRacksActFn = temporalutil.RegisterActivity(
		w, moduleName, "list_racks",
		m.activities.ListRacksActivity, temporalutil.DefaultFastTimeout,
	)
	m.getRackActFn = temporalutil.RegisterActivity(
		w, moduleName, "get_rack",
		m.activities.GetRackActivity, temporalutil.DefaultFastTimeout,
	)
	m.validateRacksActFn = temporalutil.RegisterActivity(
		w, moduleName, "validate_racks",
		m.activities.ValidateRacksActivity, temporalutil.DefaultFastTimeout,
	)
	m.validateRackActFn = temporalutil.RegisterActivity(
		w, moduleName, "validate_rack",
		m.activities.ValidateRackActivity, temporalutil.DefaultFastTimeout,
	)
	m.firmwareUpdateRackActFn = temporalutil.RegisterActivity(
		w, moduleName, "firmware_update_rack",
		m.activities.FirmwareUpdateRackActivity, temporalutil.DefaultFastTimeout,
	)
	m.firmwareUpdateRacksActFn = temporalutil.RegisterActivity(
		w, moduleName, "firmware_update_racks",
		m.activities.FirmwareUpdateRacksActivity, temporalutil.DefaultFastTimeout,
	)
	m.powerControlRackActFn = temporalutil.RegisterActivity(
		w, moduleName, "power_cycle_rack",
		m.activities.PowerControlRackActivity, temporalutil.DefaultFastTimeout,
	)
	m.powerControlRacksActFn = temporalutil.RegisterActivity(
		w, moduleName, "power_cycle_racks",
		m.activities.PowerControlRacksActivity, temporalutil.DefaultFastTimeout,
	)
	m.listRackTasksActFn = temporalutil.RegisterActivity(
		w, moduleName, "list_rack_tasks",
		m.activities.ListRackTasksActivity, temporalutil.DefaultFastTimeout,
	)
	m.getTaskActFn = temporalutil.RegisterActivity(
		w, moduleName, "get_task",
		m.activities.GetTaskActivity, temporalutil.DefaultFastTimeout,
	)
	m.waitForTaskActFn = temporalutil.RegisterActivity(
		w, moduleName, "wait_for_task",
		m.activities.WaitForTaskActivity,
		temporalutil.Timeout{
			StartToClose:    temporalutil.DefaultFastTimeout.StartToClose,
			ScheduleToClose: defaultTaskWaitTimeout,
		},
		temporalutil.WithActivityRetryPolicy(taskPollingRetryPolicy(defaultTaskPollInterval)),
	)
}

func rackStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A NICo rack", &Rack{}),
		scriptrt.MakeStarType("A component within a NICo rack", &Component{}),
		scriptrt.MakeStarType("Physical location of a NICo rack", &RackLocation{}),
		scriptrt.MakeStarType("A BMC attached to a rack component", &BMCInfo{}),
		scriptrt.MakeStarType("Expected-vs-actual validation report for racks", &RackValidationResult{}),
		scriptrt.MakeStarType("A single expected-vs-actual component difference", &ComponentDiff{}),
		scriptrt.MakeStarType("A single field difference on a component", &FieldDiff{}),
		scriptrt.MakeStarType("An asynchronous NICo task", &Task{}),
		scriptrt.MakeStarType("A native NICo task execution report", &TaskReport{}),
		scriptrt.MakeStarType("One stage in a native NICo task report", &TaskReportStage{}),
		scriptrt.MakeStarType("One step in a native NICo task report", &TaskReportStep{}),
	}
}

func taskPollingRetryPolicy(pollInterval time.Duration) *temporal.RetryPolicy {
	return &temporal.RetryPolicy{
		InitialInterval:    pollInterval,
		BackoffCoefficient: 1,
		MaximumInterval:    pollInterval,
		MaximumAttempts:    0,
	}
}

func waitForTaskActivityOptions(timeout, pollInterval time.Duration) temporalutil.ActivityOption {
	return func(options *workflow.ActivityOptions) {
		options.ScheduleToCloseTimeout = timeout
		if options.StartToCloseTimeout > timeout {
			options.StartToCloseTimeout = timeout
		}
		options.RetryPolicy = taskPollingRetryPolicy(pollInterval)
	}
}

// addRackBindings inserts the rack surface directly into the module dict.
//
// It assigns rather than returning a dict to be merged: workflow code must be
// deterministic, and ranging over a returned map trips the workflowcheck
// analyzer. Assigning also keeps the binding names in exactly one place, so a
// new binding cannot be added yet silently left out of a separate merge list.
func (m *Module) addRackBindings(dict scriptrt.StarDict) {
	dict["POWER_STATE_ON"] = scriptrt.MakeStarValue("Power on the target", PowerStateOn)
	dict["POWER_STATE_OFF"] = scriptrt.MakeStarValue("Graceful power off", PowerStateOff)
	dict["POWER_STATE_CYCLE"] = scriptrt.MakeStarValue("Graceful power cycle (restart)", PowerStateCycle)
	dict["POWER_STATE_FORCE_OFF"] = scriptrt.MakeStarValue("Forced immediate power off", PowerStateForceOff)
	dict["POWER_STATE_FORCE_CYCLE"] = scriptrt.MakeStarValue("Forced immediate power cycle", PowerStateForceCycle)

	dict["TASK_STATUS_UNKNOWN"] = scriptrt.MakeStarValue("NICo task status: unknown", TaskStatusUnknown)
	dict["TASK_STATUS_PENDING"] = scriptrt.MakeStarValue("NICo task status: pending", TaskStatusPending)
	dict["TASK_STATUS_WAITING"] = scriptrt.MakeStarValue("NICo task status: waiting", TaskStatusWaiting)
	dict["TASK_STATUS_RUNNING"] = scriptrt.MakeStarValue("NICo task status: running", TaskStatusRunning)
	dict["TASK_STATUS_SUCCEEDED"] = scriptrt.MakeStarValue("NICo task status: succeeded", TaskStatusSucceeded)
	dict["TASK_STATUS_FAILED"] = scriptrt.MakeStarValue("NICo task status: failed", TaskStatusFailed)
	dict["TASK_STATUS_TERMINATED"] = scriptrt.MakeStarValue("NICo task status: terminated", TaskStatusTerminated)

	dict["list_racks"] = scriptrt.MakeStarFn(
		"List NICo racks in a site. Set include_components to read each component's firmware_version, "+
			"which is what a campaign compares against its target milestone.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "include_components", Doc: "Include rack components, which carry firmware_version.", Optional: true, Default: false},
			{Name: "name", Doc: "Optional rack name filter.", Optional: true, Default: ""},
			{Name: "manufacturer", Doc: "Optional manufacturer filter.", Optional: true, Default: ""},
			{Name: "page_number", Doc: "Page number, starting at 1.", Optional: true, Default: 0},
			{Name: "page_size", Doc: "Page size, up to 100.", Optional: true, Default: 0},
		},
		[]scriptrt.Return{{Name: "racks", Doc: "Racks returned by NICo."}},
		func(
			ctx workflow.Context, dataHall, siteID string, includeComponents bool,
			name, manufacturer string, pageNumber, pageSize int,
		) ([]*Rack, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			racks, err := m.listRacksActFn(ctx, ListRacksArgs{
				DataHall: dataHall,
				SiteID:   siteID, IncludeComponents: includeComponents,
				Name: name, Manufacturer: manufacturer, PageNumber: pageNumber, PageSize: pageSize,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_racks activity failed: %w", err)
			}
			return racks.Racks, nil
		},
	)
	dict["get_rack"] = scriptrt.MakeStarFn(
		"Retrieve one NICo rack by UUID.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "rack_id", Doc: "NICo rack UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "include_components", Doc: "Include rack components, which carry firmware_version.", Optional: true, Default: false},
		},
		[]scriptrt.Return{{Name: "rack", Doc: "Rack returned by NICo."}},
		func(ctx workflow.Context, dataHall, rackID, siteID string, includeComponents bool) (*Rack, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			rack, err := m.getRackActFn(ctx, GetRackArgs{
				DataHall: dataHall,
				RackID:   rackID, SiteID: siteID, IncludeComponents: includeComponents,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("get_rack activity failed: %w", err)
			}
			return rack.Rack, nil
		},
	)
	dict["validate_racks"] = scriptrt.MakeStarFn(
		"Validate racks in a site by comparing NICo's expected component state against actual state.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "name", Doc: "Optional rack name filter.", Optional: true, Default: ""},
			{Name: "manufacturer", Doc: "Optional manufacturer filter.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{{Name: "validation", Doc: "Expected-versus-actual report returned by NICo."}},
		func(ctx workflow.Context, dataHall, siteID, name, manufacturer string) (*RackValidationResult, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			validation, err := m.validateRacksActFn(ctx, ValidateRacksArgs{
				DataHall: dataHall,
				SiteID:   siteID, Name: name, Manufacturer: manufacturer,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("validate_racks activity failed: %w", err)
			}
			return validation.Validation, nil
		},
	)
	dict["validate_rack"] = scriptrt.MakeStarFn(
		"Validate one rack by comparing NICo's expected component state against actual state.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "rack_id", Doc: "NICo rack UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
		},
		[]scriptrt.Return{{Name: "validation", Doc: "Expected-versus-actual report returned by NICo."}},
		func(ctx workflow.Context, dataHall, rackID, siteID string) (*RackValidationResult, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			validation, err := m.validateRackActFn(ctx, ValidateRackArgs{DataHall: dataHall, RackID: rackID, SiteID: siteID}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("validate_rack activity failed: %w", err)
			}
			return validation.Validation, nil
		},
	)
	dict["firmware_update_rack"] = scriptrt.MakeStarFn(
		"Start a firmware update for one NICo rack and return its task ID.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "rack_id", Doc: "NICo rack UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "version", Doc: "Optional NICo targeted firmware version. This is an opaque string, not a version number: for RMS-backed rack systems it carries the SOT milestone JSON itself. Empty uses NICo's configured desired version.", Optional: true, Default: ""},
			{Name: "targets", Doc: "Optional subset of tray sub-parts to update: bmc, cpld, bios, nvos, pmc, psu, dpu. Empty updates the whole bundle, except dpu which must be named explicitly. Requires version.", Optional: true, Default: []string{}},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_version_check", Doc: "Ask the firmware backend to bypass version comparison, allowing same-version reapplication and supported downgrades. Does not bypass readiness checks.", Optional: true, Default: false},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_id", Doc: "The one task ID returned for this rack."},
		},
		func(
			ctx workflow.Context, dataHall, rackID, siteID, version string, targets []string, ruleID string,
			overrideVersionCheck, overrideReadinessCheck bool,
		) (string, error) {
			if err := validateSiteID(siteID); err != nil {
				return "", err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return "", err
			}
			taskID, err := m.firmwareUpdateRackActFn(ctx, FirmwareUpdateRackArgs{
				DataHall: dataHall,
				RackID:   rackID, SiteID: siteID, Version: version, Targets: targets,
				RuleID: ruleID, OverrideVersionCheck: overrideVersionCheck,
				OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return "", fmt.Errorf("firmware_update_rack activity failed: %w", err)
			}
			return taskID.TaskID, nil
		},
	)
	dict["firmware_update_racks"] = scriptrt.MakeStarFn(
		"Start a firmware update for several NICo racks, returning one task ID per rack. "+
			"An empty rack_names list targets every rack in the site.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "rack_names", Doc: "Rack names to target. Empty targets every rack in the site."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "version", Doc: "Optional NICo targeted firmware version. This is an opaque string, not a version number: for RMS-backed rack systems it carries the SOT milestone JSON itself. Empty uses NICo's configured desired version.", Optional: true, Default: ""},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_version_check", Doc: "Ask the firmware backend to bypass version comparison, allowing same-version reapplication and supported downgrades. Does not bypass readiness checks.", Optional: true, Default: false},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_ids", Doc: "Task IDs returned by NICo, one per targeted rack."},
		},
		func(
			ctx workflow.Context, dataHall string, rackNames []string, siteID, version, ruleID string,
			overrideVersionCheck, overrideReadinessCheck bool,
		) ([]string, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.firmwareUpdateRacksActFn(ctx, FirmwareUpdateRacksArgs{
				DataHall:  dataHall,
				RackNames: rackNames, SiteID: siteID, Version: version,
				RuleID: ruleID, OverrideVersionCheck: overrideVersionCheck,
				OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("firmware_update_racks activity failed: %w", err)
			}
			return result.TaskIDs, nil
		},
	)
	dict["power_cycle_rack"] = scriptrt.MakeStarFn(
		"Apply a power state to one NICo rack and return its task ID. "+
			"NICo owns the hardware choreography; this only expresses the intent.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "rack_id", Doc: "NICo rack UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "state", Doc: "Power state: on, off, cycle, forceoff, or forcecycle.", Optional: true, Default: PowerStateCycle},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_id", Doc: "The one task ID returned for this rack."},
		},
		func(ctx workflow.Context, dataHall, rackID, siteID, state, ruleID string, overrideReadinessCheck bool) (string, error) {
			if err := validateSiteID(siteID); err != nil {
				return "", err
			}
			if !isValidPowerState(state) {
				return "", fmt.Errorf("invalid power state %q; want one of %v", state, validPowerStateNames())
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return "", err
			}
			taskID, err := m.powerControlRackActFn(ctx, PowerControlRackArgs{
				DataHall: dataHall,
				RackID:   rackID, SiteID: siteID, State: state,
				RuleID: ruleID, OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return "", fmt.Errorf("power_cycle_rack activity failed: %w", err)
			}
			return taskID.TaskID, nil
		},
	)
	dict["power_cycle_racks"] = scriptrt.MakeStarFn(
		"Apply a power state to several NICo racks, returning one task ID per rack. "+
			"An empty rack_names list targets every rack in the site.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "rack_names", Doc: "Rack names to target. Empty targets every rack in the site."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "state", Doc: "Power state: on, off, cycle, forceoff, or forcecycle.", Optional: true, Default: PowerStateCycle},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins this operation to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports target components as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "task_ids", Doc: "Task IDs returned by NICo, one per targeted rack."},
		},
		func(ctx workflow.Context, dataHall string, rackNames []string, siteID, state, ruleID string, overrideReadinessCheck bool) ([]string, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			if !isValidPowerState(state) {
				return nil, fmt.Errorf("invalid power state %q; want one of %v", state, validPowerStateNames())
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.powerControlRacksActFn(ctx, PowerControlRacksArgs{
				DataHall:  dataHall,
				RackNames: rackNames, SiteID: siteID, State: state,
				RuleID: ruleID, OverrideReadinessCheck: overrideReadinessCheck,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("power_cycle_racks activity failed: %w", err)
			}
			return result.TaskIDs, nil
		},
	)
	dict["list_rack_tasks"] = scriptrt.MakeStarFn(
		"List one page of NICo tasks for a rack in newest-first order.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "rack_id", Doc: "NICo rack UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "active_only", Doc: "Return only Pending or Running tasks.", Optional: true, Default: false},
			{Name: "include_report", Doc: "Include native execution reports, which may be large.", Optional: true, Default: false},
			{Name: "page_number", Doc: "Page number, starting at 1.", Optional: true, Default: 0},
			{Name: "page_size", Doc: "Page size, up to 100.", Optional: true, Default: 0},
		},
		[]scriptrt.Return{
			{Name: "tasks", Doc: "Tasks returned by NICo; each task exposes its ID through .id."},
		},
		func(
			ctx workflow.Context, dataHall, rackID, siteID string, activeOnly, includeReport bool,
			pageNumber, pageSize int,
		) ([]*Task, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			if rackID == "" {
				return nil, fmt.Errorf("rack_id is required")
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.listRackTasksActFn(ctx, ListRackTasksArgs{
				DataHall: dataHall,
				RackID:   rackID, SiteID: siteID, ActiveOnly: activeOnly, IncludeReport: includeReport,
				PageNumber: pageNumber, PageSize: pageSize,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_rack_tasks activity failed: %w", err)
			}
			return result.Tasks, nil
		},
	)
	dict["get_task"] = scriptrt.MakeStarFn(
		"Retrieve the current state of a NICo task without waiting for a terminal status.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "task_id", Doc: "NICo task UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
		},
		[]scriptrt.Return{
			{Name: "task", Doc: "Current NICo Task, which may still be non-terminal."},
		},
		func(ctx workflow.Context, dataHall, taskID, siteID string) (*Task, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			if taskID == "" {
				return nil, fmt.Errorf("task_id is required")
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			task, err := m.getTaskActFn(ctx, GetTaskArgs{DataHall: dataHall, TaskID: taskID, SiteID: siteID}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("get_task activity failed: %w", err)
			}
			return task.Task, nil
		},
	)
	dict["wait_for_task"] = scriptrt.MakeStarFn(
		"Wait for a NICo task to reach Succeeded, Failed, or Terminated. All terminal statuses are returned as values; timeout does not cancel the NICo task.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "task_id", Doc: "NICo task UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "timeout", Doc: "Maximum time to wait for a terminal status.", Optional: true, Default: "2h"},
			{Name: "poll_interval", Doc: "Interval between NICo task lookups.", Optional: true, Default: "1m"},
		},
		[]scriptrt.Return{
			{Name: "task", Doc: "Terminal NICo Task. Inspect .status or .succeeded to determine the outcome."},
		},
		func(ctx workflow.Context, dataHall, taskID, siteID, timeoutStr, pollIntervalStr string) (*Task, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			if taskID == "" {
				return nil, fmt.Errorf("task_id is required")
			}
			timeout, pollInterval, err := parseTaskWaitDurations(timeoutStr, pollIntervalStr)
			if err != nil {
				return nil, err
			}
			dataHall, err = m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			task, err := m.waitForTaskActFn(
				ctx, GetTaskArgs{DataHall: dataHall, TaskID: taskID, SiteID: siteID}, waitForTaskActivityOptions(timeout, pollInterval),
			).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("wait_for_task activity failed: %w", err)
			}
			return task.Task, nil
		},
	)
	dict["wait_for_tasks"] = scriptrt.MakeStarFn(
		"Wait for every NICo task to reach Succeeded, Failed, or Terminated. All terminal statuses are returned as values; timeout does not cancel NICo tasks.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "task_ids", Doc: "NICo task UUID strings. Plural long runningoperation results can be passed directly; callers using Task values must provide their IDs."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "timeout", Doc: "Maximum time to wait for all tasks to reach terminal statuses.", Optional: true, Default: "2h"},
			{Name: "poll_interval", Doc: "Interval between NICo task lookups.", Optional: true, Default: "1m"},
		},
		[]scriptrt.Return{
			{Name: "tasks", Doc: "Terminal NICo Tasks in input order. Inspect .status or .succeeded to determine each outcome."},
		},
		func(
			ctx workflow.Context, dataHall string, taskIDs []string, siteID, timeoutStr, pollIntervalStr string,
		) ([]*Task, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			for i, taskID := range taskIDs {
				if taskID == "" {
					return nil, fmt.Errorf("task_ids[%d] is required", i)
				}
			}
			timeout, pollInterval, err := parseTaskWaitDurations(timeoutStr, pollIntervalStr)
			if err != nil {
				return nil, err
			}
			dataHall, err = m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			if len(taskIDs) == 0 {
				return []*Task{}, nil
			}

			// Start every wait before resolving any result so one slow task does
			// not prevent the others from polling concurrently.
			futures := make([]temporalutil.Future[WaitForTaskResult], len(taskIDs))
			for i, taskID := range taskIDs {
				futures[i] = m.waitForTaskActFn(
					ctx, GetTaskArgs{DataHall: dataHall, TaskID: taskID, SiteID: siteID},
					waitForTaskActivityOptions(timeout, pollInterval),
				)
			}

			terminalTasks := make([]*Task, len(taskIDs))
			for i, future := range futures {
				result, err := future.Get(ctx)
				if err != nil {
					return nil, fmt.Errorf("wait_for_tasks activity for task %q failed: %w", taskIDs[i], err)
				}
				terminalTasks[i] = result.Task
			}
			return terminalTasks, nil
		},
	)
}
