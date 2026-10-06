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
	"net/http"
	"net/url"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// --- task run targets ---
//
// A task run's stats give aggregate counts; targets give the per-rack detail
// behind them. This is how a campaign identifies which rack failed rather than
// only how many did.

const (
	TargetStatusUnknown    = "Unknown"
	TargetStatusPending    = "Pending"
	TargetStatusBlocked    = "Blocked"
	TargetStatusClaimed    = "Claimed"
	TargetStatusSubmitted  = "Submitted"
	TargetStatusCompleted  = "Completed"
	TargetStatusFailed     = "Failed"
	TargetStatusTerminated = "Terminated"
	TargetStatusSkipped    = "Skipped"
)

// isFilterableTargetStatus excludes Unknown, which NICo returns on a target but
// does not accept as a filter.
func isFilterableTargetStatus(status string) bool {
	switch status {
	case TargetStatusPending, TargetStatusBlocked, TargetStatusClaimed, TargetStatusSubmitted,
		TargetStatusCompleted, TargetStatusFailed, TargetStatusTerminated, TargetStatusSkipped:
		return true
	default:
		return false
	}
}

const (
	PhaseScopeCurrentPhase              = "currentPhase"
	PhaseScopeCompletedPhases           = "completedPhases"
	PhaseScopeCurrentAndCompletedPhases = "currentAndCompletedPhases"
)

func isValidPhaseScope(scope string) bool {
	switch scope {
	case PhaseScopeCurrentPhase, PhaseScopeCompletedPhases, PhaseScopeCurrentAndCompletedPhases:
		return true
	default:
		return false
	}
}

// TaskRunTarget is one rack's slot in a task run.
type TaskRunTarget struct {
	ID            string `json:"id"`
	RunID         string `json:"runId,omitempty"`
	RackID        string `json:"rackId,omitempty"`
	SequenceIndex int    `json:"sequenceIndex"`
	PhaseIndex    int    `json:"phaseIndex"`
	Status        string `json:"status,omitempty"`
	// TaskID is null until the target is submitted, so an empty value means
	// NICo has not started this rack yet.
	TaskID  string `json:"taskId,omitempty"`
	Message string `json:"message,omitempty"`
	Created string `json:"created,omitempty"`
	Updated string `json:"updated,omitempty"`
}

func (t *TaskRunTarget) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":             scriptrt.MakeStarValue("Target UUID", t.ID),
		"run_id":         scriptrt.MakeStarValue("UUID of the task run this target belongs to", t.RunID),
		"rack_id":        scriptrt.MakeStarValue("UUID of the rack this target covers", t.RackID),
		"sequence_index": scriptrt.MakeStarValue("Position of this target in the run's overall ordering", t.SequenceIndex),
		"phase_index":    scriptrt.MakeStarValue("Zero-based phase this target belongs to", t.PhaseIndex),
		"status":         scriptrt.MakeStarValue("Target status (Unknown, Pending, Blocked, Claimed, Submitted, Completed, Failed, Terminated, or Skipped)", t.Status),
		"task_id":        scriptrt.MakeStarValue("UUID of the child task, once submitted; empty until then. Pass to get_task() for execution detail.", t.TaskID),
		"message":        scriptrt.MakeStarValue("Human-readable detail for the current status", t.Message),
		"created":        scriptrt.MakeStarValue("ISO-8601 timestamp when the target was created", t.Created),
		"updated":        scriptrt.MakeStarValue("ISO-8601 timestamp when the target was last updated", t.Updated),
		"submitted":      scriptrt.MakeStarValue("Whether NICo has created a child task for this rack yet", t.TaskID != ""),
		"failed":         scriptrt.MakeStarValue("Whether this rack failed", t.Status == TargetStatusFailed),
	}
}

type ListTaskRunTargetsArgs struct {
	DataHall   string `json:"data_hall"`
	RunID      string `json:"run_id"`
	SiteID     string `json:"site_id"`
	Status     string `json:"status,omitempty"`
	PhaseScope string `json:"phase_scope,omitempty"`
	PageNumber int    `json:"page_number,omitempty"`
	PageSize   int    `json:"page_size,omitempty"`
}

// ListTaskRunTargets fetches one page of a run's targets via
// GET /v2/org/<org>/nico/task/run/<id>/target.
func (c *client) ListTaskRunTargets(ctx context.Context, args ListTaskRunTargetsArgs) ([]*TaskRunTarget, error) {
	const operation = "list_task_run_targets"
	if args.RunID == "" {
		return nil, &definitiveResponseError{msg: operation + ": task run id is required"}
	}
	if args.Status != "" && !isFilterableTargetStatus(args.Status) {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"%s: cannot filter on target status %q", operation, args.Status)}
	}
	if args.PhaseScope != "" && !isValidPhaseScope(args.PhaseScope) {
		return nil, &definitiveResponseError{msg: fmt.Sprintf(
			"%s: unknown phase scope %q; want one of %v", operation, args.PhaseScope,
			[]string{PhaseScopeCurrentPhase, PhaseScopeCompletedPhases, PhaseScopeCurrentAndCompletedPhases})}
	}

	query := url.Values{"siteId": {args.SiteID}}
	if args.Status != "" {
		query.Set("status", args.Status)
	}
	if args.PhaseScope != "" {
		query.Set("phaseScope", args.PhaseScope)
	}
	setPagination(query, args.PageNumber, args.PageSize)

	var targets []*TaskRunTarget
	if err := c.doJSON(ctx, "GET", "nico/task/run/"+url.PathEscape(args.RunID)+"/target",
		query, nil, &targets, http.StatusOK); err != nil {
		return nil, err
	}
	return targets, nil
}

func (a *activities) ListTaskRunTargetsActivity(
	ctx context.Context, args ListTaskRunTargetsArgs,
) (*ListTaskRunTargetsResult, error) {
	entry, err := a.routeSite(args.DataHall, args.SiteID)
	if err != nil {
		return nil, err
	}

	targets, err := entry.client.ListTaskRunTargets(ctx, args)
	if err != nil {
		activity.GetLogger(ctx).Info("nico.list_task_run_targets: error",
			"cluster", entry.cluster, "run_id", args.RunID, "error", err.Error())
		return nil, classifyNICoActivityError(err)
	}
	if targets == nil {
		targets = []*TaskRunTarget{}
	}
	activity.GetLogger(ctx).Info("nico.list_task_run_targets: ok",
		"cluster", entry.cluster, "run_id", args.RunID, "count", len(targets))
	return &ListTaskRunTargetsResult{Targets: targets}, nil
}

func (m *Module) registerTaskRunTargetActivities(w worker.Worker, moduleName string) {
	m.listTaskRunTargetsActFn = temporalutil.RegisterActivity(
		w, moduleName, "list_task_run_targets",
		m.activities.ListTaskRunTargetsActivity, temporalutil.DefaultFastTimeout,
	)
}

func (m *Module) addTaskRunTargetBindings(dict scriptrt.StarDict) {
	dict["TARGET_STATUS_PENDING"] = scriptrt.MakeStarValue("Target status: not yet claimed", TargetStatusPending)
	dict["TARGET_STATUS_BLOCKED"] = scriptrt.MakeStarValue("Target status: blocked by a conflict and being retried", TargetStatusBlocked)
	dict["TARGET_STATUS_CLAIMED"] = scriptrt.MakeStarValue("Target status: claimed but not yet submitted", TargetStatusClaimed)
	dict["TARGET_STATUS_SUBMITTED"] = scriptrt.MakeStarValue("Target status: a child task is executing", TargetStatusSubmitted)
	dict["TARGET_STATUS_COMPLETED"] = scriptrt.MakeStarValue("Target status: completed successfully", TargetStatusCompleted)
	dict["TARGET_STATUS_FAILED"] = scriptrt.MakeStarValue("Target status: failed", TargetStatusFailed)
	dict["TARGET_STATUS_TERMINATED"] = scriptrt.MakeStarValue("Target status: terminated, for example by cancellation", TargetStatusTerminated)
	dict["TARGET_STATUS_SKIPPED"] = scriptrt.MakeStarValue("Target status: skipped", TargetStatusSkipped)

	dict["PHASE_SCOPE_CURRENT"] = scriptrt.MakeStarValue("Phase scope: only the phase currently executing", PhaseScopeCurrentPhase)
	dict["PHASE_SCOPE_COMPLETED"] = scriptrt.MakeStarValue("Phase scope: only phases already finished", PhaseScopeCompletedPhases)
	dict["PHASE_SCOPE_CURRENT_AND_COMPLETED"] = scriptrt.MakeStarValue("Phase scope: the current phase and every finished one", PhaseScopeCurrentAndCompletedPhases)

	dict["list_task_run_targets"] = scriptrt.MakeStarFn(
		"List the per-rack targets of a NICo task run. NICo defaults phase_scope to the current phase, so "+
			"earlier phases are excluded unless PHASE_SCOPE_CURRENT_AND_COMPLETED is passed.",
		[]scriptrt.Param{
			{Name: "data_hall", Doc: dataHallParamDoc},
			{Name: "run_id", Doc: "NICo task run UUID."},
			{Name: "site_id", Doc: "NICo site identifier."},
			{Name: "status", Doc: "Optional target status filter. Unknown cannot be filtered on.", Optional: true, Default: ""},
			{Name: "phase_scope", Doc: "Which phases to include. Empty uses NICo's default of the current phase only.", Optional: true, Default: ""},
			{Name: "page_number", Doc: "Page number, starting at 1.", Optional: true, Default: 0},
			{Name: "page_size", Doc: "Page size, up to 100.", Optional: true, Default: 0},
		},
		[]scriptrt.Return{
			{Name: "targets", Doc: "Task run targets returned by NICo."},
		},
		func(ctx workflow.Context, dataHall, runID, siteID, status, phaseScope string, pageNumber, pageSize int) ([]*TaskRunTarget, error) {
			if err := validateSiteID(siteID); err != nil {
				return nil, err
			}
			dataHall, err := m.routeDataHall(ctx, dataHall)
			if err != nil {
				return nil, err
			}
			result, err := m.listTaskRunTargetsActFn(ctx, ListTaskRunTargetsArgs{
				DataHall: dataHall,
				RunID:    runID, SiteID: siteID, Status: status, PhaseScope: phaseScope,
				PageNumber: pageNumber, PageSize: pageSize,
			}).Get(ctx)
			if err != nil {
				return nil, fmt.Errorf("list_task_run_targets activity failed: %w", err)
			}
			return result.Targets, nil
		},
	)
}
