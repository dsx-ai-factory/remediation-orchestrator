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
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
)

// --- NICo task run domain types ---
//
// A task run is a staged campaign over many targets, distinct from the Task a
// single rack or tray operation returns. It has its own status enum, its own
// lifecycle, and NICo drives it rather than the caller fanning out.

const (
	TaskRunStatusUnknown               = "Unknown"
	TaskRunStatusPending               = "Pending"
	TaskRunStatusRunning               = "Running"
	TaskRunStatusPaused                = "Paused"
	TaskRunStatusCompleted             = "Completed"
	TaskRunStatusCancelled             = "Cancelled"
	TaskRunStatusFailed                = "Failed"
	TaskRunStatusCompletedWithFailures = "CompletedWithFailures"
)

const (
	TaskRunStatusReasonUnknown              = "Unknown"
	TaskRunStatusReasonNone                 = "None"
	TaskRunStatusReasonOperatorPaused       = "OperatorPaused"
	TaskRunStatusReasonPhaseGate            = "PhaseGate"
	TaskRunStatusReasonSafetyGate           = "SafetyGate"
	TaskRunStatusReasonConflictRetryTimeout = "ConflictRetryTimeout"
)

func isTerminalTaskRunStatus(status string) bool {
	switch status {
	case TaskRunStatusCompleted, TaskRunStatusCancelled,
		TaskRunStatusFailed, TaskRunStatusCompletedWithFailures:
		return true
	default:
		return false
	}
}

// isKnownTaskRunStatus fails closed on a status this module does not know, for
// the same reason the single-task lookup does: an unknown status has unknown
// terminal semantics, and waiting on it would block until timeout.
func isKnownTaskRunStatus(status string) bool {
	switch status {
	case TaskRunStatusUnknown, TaskRunStatusPending, TaskRunStatusRunning, TaskRunStatusPaused,
		TaskRunStatusCompleted, TaskRunStatusCancelled, TaskRunStatusFailed,
		TaskRunStatusCompletedWithFailures:
		return true
	default:
		return false
	}
}

// OutcomeCounts breaks down what happened to the targets in a phase scope.
type OutcomeCounts struct {
	Completed  int `json:"completed"`
	Failed     int `json:"failed"`
	Terminated int `json:"terminated"`
	Skipped    int `json:"skipped"`
}

func (c *OutcomeCounts) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"completed":  scriptrt.MakeStarValue("Targets that completed successfully", c.Completed),
		"failed":     scriptrt.MakeStarValue("Targets that failed", c.Failed),
		"terminated": scriptrt.MakeStarValue("Targets that were terminated", c.Terminated),
		"skipped":    scriptrt.MakeStarValue("Targets that were skipped", c.Skipped),
	}
}

// PhaseScopeStats reports progress for either the current phase or the run so
// far, depending on which field of TaskRunStats holds it.
type PhaseScopeStats struct {
	PhaseIndex      int            `json:"phaseIndex"`
	SelectedTargets int            `json:"selectedTargets"`
	OutcomeCounts   *OutcomeCounts `json:"outcomeCounts,omitempty"`
}

func (s *PhaseScopeStats) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"phase_index":      scriptrt.MakeStarValue("Zero-based phase index", s.PhaseIndex),
		"selected_targets": scriptrt.MakeStarValue("Number of targets selected in this scope", s.SelectedTargets),
		"outcome_counts":   scriptrt.MakeStarValue("Per-outcome target counts", s.OutcomeCounts),
	}
}

// TaskRunStats is populated only when a single run is fetched with
// include_stats, so a run read from a list will not carry it.
type TaskRunStats struct {
	CurrentPhase    *PhaseScopeStats `json:"currentPhase,omitempty"`
	CumulativePhase *PhaseScopeStats `json:"cumulativePhase,omitempty"`
}

func (s *TaskRunStats) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"current_phase":    scriptrt.MakeStarValue("Progress within the phase currently executing", s.CurrentPhase),
		"cumulative_phase": scriptrt.MakeStarValue("Progress across every phase so far", s.CumulativePhase),
	}
}

// TaskRun is a staged campaign NICo drives across many targets.
type TaskRun struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	Description   string `json:"description,omitempty"`
	OperationType string `json:"operationType,omitempty"`
	OperationCode string `json:"operationCode,omitempty"`
	Status        string `json:"status,omitempty"`
	// StatusReason distinguishes why a run is paused, which decides whether
	// resume or advance is the correct next call.
	StatusReason  string        `json:"statusReason,omitempty"`
	StatusMessage string        `json:"statusMessage,omitempty"`
	TotalPhases   int           `json:"totalPhases,omitempty"`
	Stats         *TaskRunStats `json:"stats,omitempty"`
	Started       string        `json:"started,omitempty"`
	Finished      string        `json:"finished,omitempty"`
	Created       string        `json:"created,omitempty"`
	Updated       string        `json:"updated,omitempty"`
}

func (r *TaskRun) Attrs() scriptrt.StarDict {
	return scriptrt.StarDict{
		"id":             scriptrt.MakeStarValue("Task run UUID", r.ID),
		"name":           scriptrt.MakeStarValue("Task run name", r.Name),
		"description":    scriptrt.MakeStarValue("Task run description", r.Description),
		"operation_type": scriptrt.MakeStarValue("Operation this run performs (FirmwareControl or PowerControl)", r.OperationType),
		"operation_code": scriptrt.MakeStarValue("Operation code, for example upgrade", r.OperationCode),
		"status":         scriptrt.MakeStarValue("Run status (Unknown, Pending, Running, Paused, Completed, Cancelled, Failed, or CompletedWithFailures)", r.Status),
		"status_reason":  scriptrt.MakeStarValue("Why the run is in its current status (None, OperatorPaused, PhaseGate, SafetyGate, or ConflictRetryTimeout)", r.StatusReason),
		"status_message": scriptrt.MakeStarValue("Human-readable status detail", r.StatusMessage),
		"total_phases":   scriptrt.MakeStarValue("Number of phases the run is staged across", r.TotalPhases),
		"stats":          scriptrt.MakeStarValue("Progress counters; populated only when read with include_stats", r.Stats),
		"started":        scriptrt.MakeStarValue("ISO-8601 timestamp when the run started; empty before it begins", r.Started),
		"finished":       scriptrt.MakeStarValue("ISO-8601 timestamp when the run finished; empty while active", r.Finished),
		"created":        scriptrt.MakeStarValue("ISO-8601 timestamp when the run was created", r.Created),
		"updated":        scriptrt.MakeStarValue("ISO-8601 timestamp when the run was last updated", r.Updated),
		"terminal":       scriptrt.MakeStarValue("Whether the run has reached a terminal status", isTerminalTaskRunStatus(r.Status)),
		"paused":         scriptrt.MakeStarValue("Whether the run is currently paused", r.Status == TaskRunStatusPaused),
		"at_phase_gate":  scriptrt.MakeStarValue("Whether the run is paused at a phase gate, which advance_task_run clears", r.Status == TaskRunStatusPaused && r.StatusReason == TaskRunStatusReasonPhaseGate),
		"succeeded":      scriptrt.MakeStarValue("Whether the run completed with no target failures", r.Status == TaskRunStatusCompleted),
	}
}

// --- activity arguments ---

type ListTaskRunsArgs struct {
	DataHall      string `json:"data_hall"`
	SiteID        string `json:"site_id"`
	Status        string `json:"status,omitempty"`
	OperationType string `json:"operation_type,omitempty"`
	PageNumber    int    `json:"page_number,omitempty"`
	PageSize      int    `json:"page_size,omitempty"`
}

type GetTaskRunArgs struct {
	DataHall     string `json:"data_hall"`
	RunID        string `json:"run_id"`
	SiteID       string `json:"site_id"`
	IncludeStats bool   `json:"include_stats,omitempty"`
}

type WaitForTaskRunArgs struct {
	DataHall string `json:"data_hall"`
	RunID    string `json:"run_id"`
	SiteID   string `json:"site_id"`
}

type CreateTaskRunArgs struct {
	DataHall             string            `json:"data_hall"`
	Name                 string            `json:"name"`
	SiteID               string            `json:"site_id"`
	Operation            *TaskRunOperation `json:"operation"`
	MaxConcurrentTargets int               `json:"max_concurrent_targets"`
	Description          string            `json:"description,omitempty"`
	PhasePolicy          *PhasePolicy      `json:"phase_policy,omitempty"`
	SafetyGates          []*SafetyGate     `json:"safety_gates,omitempty"`
	RetryTimeout         string            `json:"retry_timeout,omitempty"`
	InitialRetryDelay    string            `json:"initial_retry_delay,omitempty"`
	MaxRetryDelay        string            `json:"max_retry_delay,omitempty"`
	OrderingSeed         string            `json:"ordering_seed,omitempty"`
	SelectorPercent      int               `json:"selector_percent,omitempty"`
	SelectorSeed         string            `json:"selector_seed,omitempty"`
	ExcludeRunIDs        []string          `json:"exclude_run_ids,omitempty"`
}

// TaskRunRefArgs identifies an existing run for a lifecycle transition. Reason
// is carried here because only cancel records one, and ExpectedPhaseIndex
// because only advance takes one.
type TaskRunRefArgs struct {
	DataHall           string `json:"data_hall"`
	RunID              string `json:"run_id"`
	SiteID             string `json:"site_id"`
	Reason             string `json:"reason,omitempty"`
	ExpectedPhaseIndex *int   `json:"expected_phase_index,omitempty"`
}
