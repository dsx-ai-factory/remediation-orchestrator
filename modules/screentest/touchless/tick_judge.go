// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"go.temporal.io/api/enums/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

// endedTickReasonPrefix is matched against reasons in recorded histories, so changing it
// makes earlier endings look like someone else's
const endedTickReasonPrefix = "touchless tick check: "

type tickEnding struct {
	name    string
	matches func(RunningTick) bool
	reason  string
}

// tickEndings lists only conditions a fresh tick is expected to clear; ending any other
// stuck tick would only make the next one fail the same way
var tickEndings = []tickEnding{
	{
		name: "replay error",
		matches: func(tick RunningTick) bool {
			return tick.Stuck() && tick.FailedCause == enums.WORKFLOW_TASK_FAILED_CAUSE_NON_DETERMINISTIC_ERROR
		},
		reason: endedTickReasonPrefix + "stuck on a replay error",
	},
}

type TickVerdict struct {
	State  pipeline.PipelineState
	Reason string
	End    []TickToEnd
}

type TickToEnd struct {
	WorkflowID        string
	RunID             string
	Condition         string
	TerminationReason string
}

type TickFacts struct {
	Schedules  []TickSchedule
	Running    []RunningTick
	LastClosed *ClosedTick
	// StoredState is what the previous check recorded
	StoredState pipeline.PipelineState
}

type TickSchedule struct {
	Name   string
	Paused bool
	// NextTickAt is zero when Temporal lists no upcoming action
	NextTickAt time.Time
}

type RunningTick struct {
	WorkflowID string
	RunID      string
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

// Stuck starts at the second attempt because a first attempt has not failed yet
func (t RunningTick) Stuck() bool {
	return t.Attempt >= 2
}

func (t *ClosedTick) failed() bool {
	return t != nil && (t.Status == enums.WORKFLOW_EXECUTION_STATUS_FAILED || t.Status == enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT)
}

func (t *ClosedTick) endedByCheck() bool {
	return t != nil && strings.HasPrefix(t.Reason, endedTickReasonPrefix)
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

// NextTickAt is zero when no unpaused schedule has a known next tick
func (f TickFacts) NextTickAt() time.Time {
	var next time.Time
	for _, schedule := range f.Schedules {
		if schedule.Paused || schedule.NextTickAt.IsZero() {
			continue
		}
		if next.IsZero() || schedule.NextTickAt.Before(next) {
			next = schedule.NextTickAt
		}
	}
	return next
}

func JudgeTicks(facts TickFacts) TickVerdict {
	if len(facts.Schedules) == 0 {
		return TickVerdict{}
	}
	var end []TickToEnd
	var stuck []string
	for _, tick := range facts.Running {
		if !tick.Stuck() {
			continue
		}
		i := slices.IndexFunc(tickEndings, func(ending tickEnding) bool { return ending.matches(tick) })
		if i < 0 {
			stuck = append(stuck, describeStuckTick(tick))
			continue
		}
		ending := tickEndings[i]
		end = append(end, TickToEnd{WorkflowID: tick.WorkflowID, RunID: tick.RunID, Condition: ending.name, TerminationReason: ending.reason})
	}
	var paused []string
	for _, schedule := range facts.Schedules {
		if schedule.Paused {
			paused = append(paused, schedule.Name)
		}
	}

	verdict := TickVerdict{State: pipeline.PipelineStateOK, Reason: facts.LastClosed.describe(), End: end}
	switch {
	case len(stuck) > 0:
		verdict.State, verdict.Reason = pipeline.PipelineStateFailed, strings.Join(stuck, "; ")
	case len(paused) == len(facts.Schedules):
		verdict.State, verdict.Reason = pipeline.PipelineStatePaused, "every schedule is paused"
		if facts.LastClosed.failed() {
			verdict.Reason += "; " + facts.LastClosed.describe()
		}
	case facts.LastClosed.endedByCheck() && (len(end) > 0 || facts.StoredState == pipeline.PipelineStateFailed):
		verdict.State = pipeline.PipelineStateFailed
		verdict.Reason = "no tick has completed since the check ended one " + strings.TrimPrefix(facts.LastClosed.Reason, endedTickReasonPrefix)
	case facts.LastClosed.failed():
		verdict.State = pipeline.PipelineStateFailed
	case len(paused) > 0:
		verdict.Reason += "; paused schedules: " + strings.Join(paused, ", ")
	}
	return verdict
}

func describeStuckTick(tick RunningTick) string {
	if tick.FailedCause == enums.WORKFLOW_TASK_FAILED_CAUSE_UNSPECIFIED {
		return fmt.Sprintf("tick %s is stuck: its workflow task timed out", tick.WorkflowID)
	}
	return fmt.Sprintf("tick %s is stuck: its workflow task failed with %s", tick.WorkflowID, tick.FailedCause)
}
