// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentestfact

import (
	"time"

	"github.com/google/uuid"
)

// RunStatus describes execution progress. The workflow's return value is a separate outcome.
type RunStatus string

const (
	RunStatusNotStarted RunStatus = "NOT_STARTED"
	RunStatusRunning    RunStatus = "RUNNING"
	RunStatusCompleted  RunStatus = "COMPLETED"
	RunStatusFailed     RunStatus = "FAILED"
	RunStatusCanceled   RunStatus = "CANCELED"
)

// RunState records one execution of a saved request. ID is the stable run UUID.
// WorkflowID and RunID identify the wrapper; TestWorkflowID and TestRunID identify its script.
type RunState struct {
	ID             string     `json:"id"`
	RequestID      string     `json:"request_id"`
	WorkflowID     string     `json:"workflow_id"`
	RunID          string     `json:"run_id"`
	TestWorkflowID string     `json:"test_workflow_id"`
	TestRunID      string     `json:"test_run_id"`
	ScriptID       *uuid.UUID `json:"script_id,omitempty"`
	Status         RunStatus  `json:"status"`
	Outcome        any        `json:"outcome"`
	Error          string     `json:"error"`
	StartedAt      time.Time  `json:"started_at"`
}

// RunResult preserves the script's return value without imposing a test result format.
type RunResult struct {
	Outcome any `json:"outcome"`
}
