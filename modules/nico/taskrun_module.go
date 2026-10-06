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

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// A campaign runs far longer than a single rack or tray operation, so the
// default wait is generous and polls less often than wait_for_task.
const (
	defaultTaskRunWaitTimeout  = 24 * time.Hour
	defaultTaskRunPollInterval = 5 * time.Minute
)

func (m *Module) registerTaskRunActivities(w worker.Worker, moduleName string) {
	m.listTaskRunsActFn = temporalutil.RegisterActivity(
		w, moduleName, "list_task_runs",
		m.activities.ListTaskRunsActivity, temporalutil.DefaultFastTimeout,
	)
	m.getTaskRunActFn = temporalutil.RegisterActivity(
		w, moduleName, "get_task_run",
		m.activities.GetTaskRunActivity, temporalutil.DefaultFastTimeout,
	)
	m.createTaskRunActFn = temporalutil.RegisterActivity(
		w, moduleName, "create_task_run",
		m.activities.CreateTaskRunActivity, temporalutil.DefaultFastTimeout,
	)
	m.pauseTaskRunActFn = temporalutil.RegisterActivity(
		w, moduleName, "pause_task_run",
		m.activities.PauseTaskRunActivity, temporalutil.DefaultFastTimeout,
	)
	m.resumeTaskRunActFn = temporalutil.RegisterActivity(
		w, moduleName, "resume_task_run",
		m.activities.ResumeTaskRunActivity, temporalutil.DefaultFastTimeout,
	)
	m.advanceTaskRunActFn = temporalutil.RegisterActivity(
		w, moduleName, "advance_task_run",
		m.activities.AdvanceTaskRunActivity, temporalutil.DefaultFastTimeout,
	)
	m.cancelTaskRunActFn = temporalutil.RegisterActivity(
		w, moduleName, "cancel_task_run",
		m.activities.CancelTaskRunActivity, temporalutil.DefaultFastTimeout,
	)
	m.waitForTaskRunActFn = temporalutil.RegisterActivity(
		w, moduleName, "wait_for_task_run",
		m.activities.WaitForTaskRunActivity,
		temporalutil.Timeout{
			StartToClose:    temporalutil.DefaultFastTimeout.StartToClose,
			ScheduleToClose: defaultTaskRunWaitTimeout,
		},
		temporalutil.WithActivityRetryPolicy(taskPollingRetryPolicy(defaultTaskRunPollInterval)),
	)
	m.registerTaskRunTargetActivities(w, moduleName)
}

func taskRunStarTypes() []scriptrt.StarType {
	return []scriptrt.StarType{
		scriptrt.MakeStarType("A NICo task run, a staged campaign over many targets", &TaskRun{}),
		scriptrt.MakeStarType("Progress counters for a task run", &TaskRunStats{}),
		scriptrt.MakeStarType("Progress within one task run phase scope", &PhaseScopeStats{}),
		scriptrt.MakeStarType("Per-outcome target counts", &OutcomeCounts{}),
		scriptrt.MakeStarType("What a task run performs", &TaskRunOperation{}),
		scriptrt.MakeStarType("The firmware branch of a task run operation", &FirmwareOperation{}),
		scriptrt.MakeStarType("How a task run is staged across phases", &PhasePolicy{}),
		scriptrt.MakeStarType("A threshold that pauses a task run", &SafetyGate{}),
		scriptrt.MakeStarType("One rack's slot in a task run", &TaskRunTarget{}),
	}
}

// addTaskRunBindings inserts the task run surface directly into the module
// dict, assigning rather than merging for the same determinism reason the rack
// and tray bindings do.
func (m *Module) addTaskRunBindings(dict scriptrt.StarDict) {
	dict["TASK_RUN_STATUS_UNKNOWN"] = scriptrt.MakeStarValue("Task run status: unknown", TaskRunStatusUnknown)
	dict["TASK_RUN_STATUS_PENDING"] = scriptrt.MakeStarValue("Task run status: created but not started", TaskRunStatusPending)
	dict["TASK_RUN_STATUS_RUNNING"] = scriptrt.MakeStarValue("Task run status: executing", TaskRunStatusRunning)
	dict["TASK_RUN_STATUS_PAUSED"] = scriptrt.MakeStarValue("Task run status: paused", TaskRunStatusPaused)
	dict["TASK_RUN_STATUS_COMPLETED"] = scriptrt.MakeStarValue("Task run status: every target completed", TaskRunStatusCompleted)
	dict["TASK_RUN_STATUS_CANCELLED"] = scriptrt.MakeStarValue("Task run status: cancelled", TaskRunStatusCancelled)
	dict["TASK_RUN_STATUS_FAILED"] = scriptrt.MakeStarValue("Task run status: failed", TaskRunStatusFailed)
	dict["TASK_RUN_STATUS_COMPLETED_WITH_FAILURES"] = scriptrt.MakeStarValue(
		"Task run status: finished with some targets failed", TaskRunStatusCompletedWithFailures)

	dict["TASK_RUN_REASON_NONE"] = scriptrt.MakeStarValue("Task run status reason: none", TaskRunStatusReasonNone)
	dict["TASK_RUN_REASON_OPERATOR_PAUSED"] = scriptrt.MakeStarValue(
		"Task run status reason: an operator paused the run; resume_task_run clears it", TaskRunStatusReasonOperatorPaused)
	dict["TASK_RUN_REASON_PHASE_GATE"] = scriptrt.MakeStarValue(
		"Task run status reason: a phase completed and is waiting at a gate; advance_task_run clears it", TaskRunStatusReasonPhaseGate)
	dict["TASK_RUN_REASON_SAFETY_GATE"] = scriptrt.MakeStarValue(
		"Task run status reason: a safety gate tripped", TaskRunStatusReasonSafetyGate)
	dict["TASK_RUN_REASON_CONFLICT_RETRY_TIMEOUT"] = scriptrt.MakeStarValue(
		"Task run status reason: conflict retries timed out", TaskRunStatusReasonConflictRetryTimeout)

	dict["OPERATION_TYPE_FIRMWARE_CONTROL"] = scriptrt.MakeStarValue("Task run operation type: firmware", OperationTypeFirmwareControl)
	dict["OPERATION_TYPE_POWER_CONTROL"] = scriptrt.MakeStarValue("Task run operation type: power", OperationTypePowerControl)

	dict["GATE_SCOPE_CURRENT_PHASE"] = scriptrt.MakeStarValue("Safety gate scope: the phase currently executing", GateScopeCurrentPhase)
	dict["GATE_SCOPE_CUMULATIVE_RUN"] = scriptrt.MakeStarValue("Safety gate scope: every phase so far", GateScopeCumulativeRun)

	m.addTaskRunConstructors(dict)
	m.addTaskRunTargetBindings(dict)

	dict["list_task_runs"] = scriptrt.MakeStarFn(
		"List NICo task runs in a site.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "status", Doc: "Optional status filter. Unknown cannot be filtered on.", Optional: true, Default: ""},
			{Name: "operation_type", Doc: "Optional operation type filter: FirmwareControl or PowerControl.", Optional: true, Default: ""},
			{Name: "page_number", Doc: "Page number, starting at 1.", Optional: true, Default: 0},
			{Name: "page_size", Doc: "Page size, up to 100.", Optional: true, Default: 0},
		},
		[]scriptrt.Return{
			{Name: "runs", Doc: "Task runs returned by NICo."},
		},
		func(ctx workflow.Context, dataHall, siteID, status, operationType string, pageNumber, pageSize int) ([]*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.listTaskRunsActFn(ctx, ListTaskRunsArgs{
				DataHall: dataHall,
				SiteID:   siteID, Status: status, OperationType: operationType,
				PageNumber: pageNumber, PageSize: pageSize,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_task_runs activity failed: %w", err)
			}
			return result.TaskRuns, nil
		},
	)
	dict["get_task_run"] = scriptrt.MakeStarFn(
		"Retrieve one NICo task run by UUID.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "run_id", Doc: "NICo task run UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "include_stats", Doc: "Include per-phase progress counters, which NICo omits by default.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "run", Doc: "The task run returned by NICo."},
		},
		func(ctx workflow.Context, dataHall, runID, siteID string, includeStats bool) (*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			run, err := m.getTaskRunActFn(ctx, GetTaskRunArgs{
				DataHall: dataHall,
				RunID:    runID, SiteID: siteID, IncludeStats: includeStats,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("get_task_run activity failed: %w", err)
			}
			return run.TaskRun, nil
		},
	)
	dict["create_task_run"] = scriptrt.MakeStarFn(
		"Create a NICo task run, a staged campaign NICo drives across many targets. "+
			"The run is created Pending. Build operation with nico.firmware_operation(), phase_policy with one of "+
			"nico.phase_policy_equal(), nico.phase_policy_percentage(), or nico.phase_policy_count(), and safety_gates "+
			"with nico.failure_rate_gate() or nico.failure_count_gate().",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "name", Doc: "Name for the run."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "operation", Doc: "What the run performs, from nico.firmware_operation()."},
			{Name: "max_concurrent_targets", Doc: "Maximum targets NICo works on at once. Must be positive."},
			{Name: "description", Doc: "Optional description recorded with the run.", Optional: true, Default: ""},
			{Name: "phase_policy", Doc: "Optional phase staging. Omit to run a single phase over every target.", Optional: true, Default: (*PhasePolicy)(nil)},
			{Name: "safety_gates", Doc: "Optional thresholds that pause the run. NICo composes them with OR, so any one tripping pauses.", Optional: true, Default: []*SafetyGate{}},
			{Name: "retry_timeout", Doc: "Optional total time to keep retrying targets held up by a conflict, for example 30m.", Optional: true, Default: ""},
			{Name: "initial_retry_delay", Doc: "Optional first conflict retry delay, for example 10s.", Optional: true, Default: ""},
			{Name: "max_retry_delay", Doc: "Optional ceiling for conflict retry backoff, for example 5m.", Optional: true, Default: ""},
			{Name: "ordering_seed", Doc: "Optional seed for random target ordering. NICo generates and stores one when omitted.", Optional: true, Default: ""},
			{Name: "selector_percent", Doc: "Optional percentage of the candidate scope to target. Omit or use 100 for everything.", Optional: true, Default: 0},
			{Name: "selector_seed", Doc: "Optional seed for the percentage selector. NICo generates and stores one when omitted.", Optional: true, Default: ""},
			{Name: "exclude_run_ids", Doc: "Optional prior run UUIDs whose targets this run should skip.", Optional: true, Default: []string{}},
		},
		[]scriptrt.Return{
			{Name: "run", Doc: "The created TaskRun, in Pending."},
		},
		func(
			ctx workflow.Context, dataHall, name, siteID string, operation *TaskRunOperation,
			maxConcurrentTargets int, description string, phasePolicy *PhasePolicy,
			safetyGates []*SafetyGate, retryTimeout, initialRetryDelay, maxRetryDelay,
			orderingSeed string, selectorPercent int, selectorSeed string, excludeRunIDs []string,
		) (*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			run, err := m.createTaskRunActFn(ctx, CreateTaskRunArgs{
				DataHall: dataHall,
				Name:     name, SiteID: siteID, Operation: operation,
				MaxConcurrentTargets: maxConcurrentTargets, Description: description,
				PhasePolicy: phasePolicy, SafetyGates: safetyGates,
				RetryTimeout: retryTimeout, InitialRetryDelay: initialRetryDelay,
				MaxRetryDelay: maxRetryDelay, OrderingSeed: orderingSeed,
				SelectorPercent: selectorPercent, SelectorSeed: selectorSeed,
				ExcludeRunIDs: excludeRunIDs,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("create_task_run activity failed: %w", err)
			}
			return run.TaskRun, nil
		},
	)
	dict["pause_task_run"] = scriptrt.MakeStarFn(
		"Pause a NICo task run so no further targets are claimed. Targets already in flight run to completion, "+
			"so the returned run is the last known state rather than a settled one. Pausing a paused run is a no-op.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "run_id", Doc: "NICo task run UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
		},
		[]scriptrt.Return{
			{Name: "run", Doc: "The TaskRun's last known state."},
		},
		func(ctx workflow.Context, dataHall, runID, siteID string) (*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.pauseTaskRunActFn(ctx, TaskRunRefArgs{DataHall: dataHall, RunID: runID, SiteID: siteID}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("pause_task_run activity failed: %w", err)
			}
			return result.TaskRun, nil
		},
	)
	dict["resume_task_run"] = scriptrt.MakeStarFn(
		"Resume a NICo task run an operator paused. This does not clear a phase gate: a run whose status_reason "+
			"is PhaseGate needs advance_task_run instead.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "run_id", Doc: "NICo task run UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
		},
		[]scriptrt.Return{
			{Name: "run", Doc: "The TaskRun's last known state."},
		},
		func(ctx workflow.Context, dataHall, runID, siteID string) (*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.resumeTaskRunActFn(ctx, TaskRunRefArgs{DataHall: dataHall, RunID: runID, SiteID: siteID}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("resume_task_run activity failed: %w", err)
			}
			return result.TaskRun, nil
		},
	)
	dict["advance_task_run"] = scriptrt.MakeStarFn(
		"Release a NICo task run held at a phase gate into its next phase. A run staged with auto_advance off "+
			"pauses after every completed phase, so a phased campaign calls this between phases. "+
			"Pass expected_phase_index to guard against opening the wrong phase: NICo rejects the advance when "+
			"the phase that would open is not the one given.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "run_id", Doc: "NICo task run UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "expected_phase_index", Doc: "Zero-based index of the phase expected to open. Negative means no guard, which lets NICo advance whichever phase is next.", Optional: true, Default: -1},
		},
		[]scriptrt.Return{
			{Name: "run", Doc: "The TaskRun's last known state."},
		},
		func(ctx workflow.Context, dataHall, runID, siteID string, expectedPhaseIndex int) (*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			// Phase indices are zero-based, so the "unset" sentinel has to be
			// negative rather than the zero value.
			var guard *int
			if expectedPhaseIndex >= 0 {
				guard = &expectedPhaseIndex
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.advanceTaskRunActFn(ctx, TaskRunRefArgs{
				DataHall: dataHall,
				RunID:    runID, SiteID: siteID, ExpectedPhaseIndex: guard,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("advance_task_run activity failed: %w", err)
			}
			return result.TaskRun, nil
		},
	)
	dict["cancel_task_run"] = scriptrt.MakeStarFn(
		"Cancel a NICo task run. Cancellation is best effort: it cascades to the current phase's in-flight tasks "+
			"and leaves unclaimed targets unstarted. Cancelling a terminal run returns its last known state.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "run_id", Doc: "NICo task run UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "reason", Doc: "Optional free-form reason NICo records with the cancellation.", Optional: true, Default: ""},
		},
		[]scriptrt.Return{
			{Name: "run", Doc: "The TaskRun's last known state."},
		},
		func(ctx workflow.Context, dataHall, runID, siteID, reason string) (*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.cancelTaskRunActFn(ctx, TaskRunRefArgs{
				DataHall: dataHall,
				RunID:    runID, SiteID: siteID, Reason: reason,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("cancel_task_run activity failed: %w", err)
			}
			return result.TaskRun, nil
		},
	)
	dict["wait_for_task_run"] = scriptrt.MakeStarFn(
		"Wait for a NICo task run to finish or pause. Every terminal status is returned as a value, and a paused "+
			"run is returned too rather than waited on, because only an operator or an advance clears a pause. "+
			"Inspect .terminal, .paused, and .status_reason to decide what to do next. Timeout does not cancel the run.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "run_id", Doc: "NICo task run UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "timeout", Doc: "Maximum time to wait for a terminal or paused status.", Optional: true, Default: "24h"},
			{Name: "poll_interval", Doc: "Interval between NICo task run lookups.", Optional: true, Default: "5m"},
		},
		[]scriptrt.Return{
			{Name: "run", Doc: "The TaskRun, either terminal or paused."},
		},
		func(ctx workflow.Context, dataHall, runID, siteID, timeoutStr, pollIntervalStr string) (*TaskRun, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			timeout, err := time.ParseDuration(timeoutStr)
			if err != nil || timeout <= 0 {
				return nil, fmt.Errorf("invalid timeout %q: must be a positive duration", timeoutStr)
			}
			pollInterval, err := time.ParseDuration(pollIntervalStr)
			if err != nil || pollInterval <= 0 {
				return nil, fmt.Errorf("invalid poll_interval %q: must be a positive duration", pollIntervalStr)
			}
			if pollInterval > timeout {
				return nil, fmt.Errorf("poll_interval %s exceeds timeout %s", pollInterval, timeout)
			}
			dataHall, err = m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.waitForTaskRunActFn(
				ctx, WaitForTaskRunArgs{DataHall: dataHall, RunID: runID, SiteID: siteID},
				waitForTaskActivityOptions(timeout, pollInterval),
			).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("wait_for_task_run activity failed: %w", err)
			}
			return result.TaskRun, nil
		},
	)
}

// addTaskRunConstructors exposes the structural parts of a task run request as
// value builders. NICo models the operation and the phase policy as one-ofs and
// the safety gates as a list, so building them here keeps create_task_run's own
// arguments to scalars and makes an invalid combination unrepresentable.
func (m *Module) addTaskRunConstructors(dict scriptrt.StarDict) {
	dict["firmware_operation"] = scriptrt.MakeStarFn(
		"Build the firmware operation for create_task_run().",
		[]scriptrt.Param{
			{Name: "version", Doc: "NICo targeted firmware version. This is an opaque string, not a version number: for RMS-backed rack systems it carries the SOT milestone JSON itself."},
			{Name: "sub_targets", Doc: "Optional subset of tray sub-parts to update: bmc, cpld, bios, nvos, pmc, psu, dpu. Empty updates the whole bundle.", Optional: true, Default: []string{}},
			{Name: "rule_id", Doc: "Optional Flow Operation Rule UUID. Pins the run to that rule instead of Flow's default rule resolution.", Optional: true, Default: ""},
			{Name: "override_version_check", Doc: "Ask the firmware backend to bypass version comparison, allowing same-version reapplication and supported downgrades. Does not bypass readiness checks.", Optional: true, Default: false},
			{Name: "override_readiness_check", Doc: "Proceed even when NICo reports targets as not ready. Intended for operator-supervised maintenance.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "operation", Doc: "TaskRunOperation to pass to create_task_run()."},
		},
		func(
			_ workflow.Context, version string, subTargets []string, ruleID string,
			overrideVersionCheck, overrideReadinessCheck bool,
		) (*TaskRunOperation, error) {
			if version == "" {
				return nil, fmt.Errorf("version is required")
			}
			for _, target := range subTargets {
				if !isValidFirmwareTarget(target) {
					return nil, fmt.Errorf("unknown firmware sub-target %q; want one of %v", target, firmwareTargetNames())
				}
			}
			return &TaskRunOperation{Firmware: &FirmwareOperation{
				Version: version, SubTargets: subTargets, RuleID: ruleID,
				OverrideVersionCheck: overrideVersionCheck, OverrideReadinessCheck: overrideReadinessCheck,
			}}, nil
		},
	)
	dict["phase_policy_equal"] = scriptrt.MakeStarFn(
		"Stage a task run across a number of equally sized phases.",
		[]scriptrt.Param{
			{Name: "phase_count", Doc: "Number of phases. NICo rejects a count larger than the number of selected targets."},
			{Name: "auto_advance", Doc: "Advance between phases without pausing at a phase gate.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "phase_policy", Doc: "PhasePolicy to pass to create_task_run()."},
		},
		func(_ workflow.Context, phaseCount int, autoAdvance bool) (*PhasePolicy, error) {
			policy := &PhasePolicy{Equal: &PhaseCountPolicy{PhaseCount: phaseCount}, AutoAdvance: autoAdvance}
			return policy, validatePhasePolicy(policy)
		},
	)
	dict["phase_policy_percentage"] = scriptrt.MakeStarFn(
		"Stage a task run across phases sized as percentages of the selected targets. The percentages must total 100.",
		[]scriptrt.Param{
			{Name: "phases", Doc: "Percentage per phase, in phase order. Must total 100."},
			{Name: "auto_advance", Doc: "Advance between phases without pausing at a phase gate.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "phase_policy", Doc: "PhasePolicy to pass to create_task_run()."},
		},
		func(_ workflow.Context, phases []int, autoAdvance bool) (*PhasePolicy, error) {
			policy := &PhasePolicy{Percentage: &PhaseListPolicy{Phases: phases}, AutoAdvance: autoAdvance}
			return policy, validatePhasePolicy(policy)
		},
	)
	dict["phase_policy_count"] = scriptrt.MakeStarFn(
		"Stage a task run across phases sized as absolute target counts. NICo adds a final phase covering whatever remains.",
		[]scriptrt.Param{
			{Name: "phases", Doc: "Target count per phase, in phase order."},
			{Name: "auto_advance", Doc: "Advance between phases without pausing at a phase gate.", Optional: true, Default: false},
		},
		[]scriptrt.Return{
			{Name: "phase_policy", Doc: "PhasePolicy to pass to create_task_run()."},
		},
		func(_ workflow.Context, phases []int, autoAdvance bool) (*PhasePolicy, error) {
			policy := &PhasePolicy{Count: &PhaseListPolicy{Phases: phases}, AutoAdvance: autoAdvance}
			return policy, validatePhasePolicy(policy)
		},
	)
	dict["failure_rate_gate"] = scriptrt.MakeStarFn(
		"Build a safety gate that pauses a task run when the failure percentage crosses a threshold.",
		[]scriptrt.Param{
			{Name: "threshold_percent", Doc: "Failure percentage that trips the gate."},
			{Name: "scope", Doc: "Whether the threshold applies to the current phase or the cumulative run.", Optional: true, Default: GateScopeCurrentPhase},
		},
		[]scriptrt.Return{
			{Name: "gate", Doc: "SafetyGate to pass to create_task_run()."},
		},
		func(_ workflow.Context, thresholdPercent int, scope string) (*SafetyGate, error) {
			if thresholdPercent <= 0 || thresholdPercent > 100 {
				return nil, fmt.Errorf("threshold_percent must be between 1 and 100, got %d", thresholdPercent)
			}
			if !isValidGateScope(scope) {
				return nil, fmt.Errorf("unknown gate scope %q; want %s or %s", scope, GateScopeCurrentPhase, GateScopeCumulativeRun)
			}
			return &SafetyGate{FailureRate: &FailureRateGate{ThresholdPercent: thresholdPercent, Scope: scope}}, nil
		},
	)
	dict["failure_count_gate"] = scriptrt.MakeStarFn(
		"Build a safety gate that pauses a task run when the number of failures crosses a threshold.",
		[]scriptrt.Param{
			{Name: "threshold_count", Doc: "Number of failures that trips the gate."},
			{Name: "scope", Doc: "Whether the threshold applies to the current phase or the cumulative run.", Optional: true, Default: GateScopeCurrentPhase},
		},
		[]scriptrt.Return{
			{Name: "gate", Doc: "SafetyGate to pass to create_task_run()."},
		},
		func(_ workflow.Context, thresholdCount int, scope string) (*SafetyGate, error) {
			if thresholdCount <= 0 {
				return nil, fmt.Errorf("threshold_count must be positive, got %d", thresholdCount)
			}
			if !isValidGateScope(scope) {
				return nil, fmt.Errorf("unknown gate scope %q; want %s or %s", scope, GateScopeCurrentPhase, GateScopeCumulativeRun)
			}
			return &SafetyGate{FailureCount: &FailureCountGate{ThresholdCount: thresholdCount, Scope: scope}}, nil
		},
	)
}
