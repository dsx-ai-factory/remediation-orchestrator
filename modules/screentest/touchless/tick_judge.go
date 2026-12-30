// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"fmt"
	"strings"
	"time"

	"go.temporal.io/api/enums/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

type TickFacts struct {
	Schedules  []TickSchedule
	Running    []RunningTick
	LastClosed *ClosedTick
}

type TickSchedule struct {
	Name   string
	Paused bool
}

type RunningTick struct {
	WorkflowID string
	Attempt    int32
	// FailedCause is unspecified when the workflow task timed out, which records no cause
	FailedCause enums.WorkflowTaskFailedCause
}

type ClosedTick struct {
	WorkflowID string
	Status     enums.WorkflowExecutionStatus
	ClosedAt   time.Time
	// only a terminated tick records these
	Reason   string
	Identity string
}

func (t *ClosedTick) failed() bool {
	return t != nil && (t.Status == enums.WORKFLOW_EXECUTION_STATUS_FAILED || t.Status == enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT)
}

func (t *ClosedTick) describe() string {
	if t == nil {
		return "no finished tick on record"
	}
	text := fmt.Sprintf("last tick %s closed as %s at %s", t.WorkflowID, t.Status, t.ClosedAt.UTC().Format(time.RFC3339))
	if t.Identity != "" {
		text += " by " + t.Identity
	}
	if t.Reason != "" {
		text += ": " + t.Reason
	}
	return text
}

func JudgeTicks(facts TickFacts) (pipeline.PipelineState, string) {
	if len(facts.Schedules) == 0 {
		return "", ""
	}
	var paused []string
	for _, schedule := range facts.Schedules {
		if schedule.Paused {
			paused = append(paused, schedule.Name)
		}
	}
	for _, tick := range facts.Running {
		if tick.Attempt < 2 {
			continue
		}
		switch tick.FailedCause {
		case enums.WORKFLOW_TASK_FAILED_CAUSE_NON_DETERMINISTIC_ERROR:
			return pipeline.PipelineStateFailed, fmt.Sprintf("tick %s is stuck on a replay error (%s)", tick.WorkflowID, tick.FailedCause)
		case enums.WORKFLOW_TASK_FAILED_CAUSE_UNSPECIFIED:
			return pipeline.PipelineStateFailed, fmt.Sprintf("tick %s is stuck: its workflow task timed out", tick.WorkflowID)
		default:
			return pipeline.PipelineStateFailed, fmt.Sprintf("tick %s is stuck: its workflow task failed with %s", tick.WorkflowID, tick.FailedCause)
		}
	}
	if len(paused) == len(facts.Schedules) {
		reason := "every schedule is paused"
		if facts.LastClosed.failed() {
			reason += "; " + facts.LastClosed.describe()
		}
		return pipeline.PipelineStatePaused, reason
	}
	if facts.LastClosed.failed() {
		return pipeline.PipelineStateFailed, facts.LastClosed.describe()
	}
	reason := facts.LastClosed.describe()
	if len(paused) > 0 {
		reason += "; paused schedules: " + strings.Join(paused, ", ")
	}
	return pipeline.PipelineStateOK, reason
}
