// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
	"slices"
	"strings"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
)

func TestJudgeTicks(t *testing.T) {
	t.Parallel()
	closed := func(status enums.WorkflowExecutionStatus) *ClosedTick {
		return &ClosedTick{WorkflowID: "tick-1", Status: status, ClosedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	}
	terminated := closed(enums.WORKFLOW_EXECUTION_STATUS_TERMINATED)
	terminated.Reason, terminated.Identity = "cleanup", "operator"
	live, paused := TickSchedule{Name: "live"}, TickSchedule{Name: "weekend", Paused: true}
	stuck := func(cause enums.WorkflowTaskFailedCause) []RunningTick {
		return []RunningTick{{WorkflowID: "tick-2", Attempt: 1}, {WorkflowID: "tick-3", RunID: "run-3", Attempt: 2, FailedCause: cause}}
	}

	replayStuck := stuck(enums.WORKFLOW_TASK_FAILED_CAUSE_NON_DETERMINISTIC_ERROR)
	endTick3 := []TickToEnd{{WorkflowID: "tick-3", RunID: "run-3", Condition: "replay error", TerminationReason: tickEndings[0].reason}}
	endedByCheck := closed(enums.WORKFLOW_EXECUTION_STATUS_TERMINATED)
	endedByCheck.Reason = tickEndings[0].reason

	for name, tc := range map[string]struct {
		facts  TickFacts
		state  pipeline.PipelineState
		reason []string
		end    []TickToEnd
	}{
		"nothing schedules it": {},
		"ended tick with a clean history": {
			facts: TickFacts{
				Schedules: []TickSchedule{live}, Running: replayStuck,
				LastClosed: closed(enums.WORKFLOW_EXECUTION_STATUS_COMPLETED),
			},
			state: pipeline.PipelineStateOK,
			end:   endTick3,
		},
		"ended tick while every schedule is paused": {
			facts:  TickFacts{Schedules: []TickSchedule{paused}, Running: replayStuck},
			state:  pipeline.PipelineStatePaused,
			reason: []string{"paused"},
			end:    endTick3,
		},
		"ended tick right after another": {
			facts:  TickFacts{Schedules: []TickSchedule{live}, Running: replayStuck, LastClosed: endedByCheck},
			state:  pipeline.PipelineStateFailed,
			reason: []string{"no tick has completed", "stuck on a replay error"},
			end:    endTick3,
		},
		"no tick closed since a repeated replay error": {
			facts:  TickFacts{Schedules: []TickSchedule{live}, LastClosed: endedByCheck, StoredState: pipeline.PipelineStateFailed},
			state:  pipeline.PipelineStateFailed,
			reason: []string{"no tick has completed", "stuck on a replay error"},
		},
		"no tick closed since a single replay error": {
			facts: TickFacts{Schedules: []TickSchedule{live}, LastClosed: endedByCheck, StoredState: pipeline.PipelineStateOK},
			state: pipeline.PipelineStateOK,
		},
		"other stuck tick names its cause": {
			facts: TickFacts{
				Schedules: []TickSchedule{live},
				Running:   stuck(enums.WORKFLOW_TASK_FAILED_CAUSE_WORKFLOW_WORKER_UNHANDLED_FAILURE),
			},
			state:  pipeline.PipelineStateFailed,
			reason: []string{"tick-3", "WorkflowWorkerUnhandledFailure"},
		},
		"pause outranks a failed last tick": {
			facts:  TickFacts{Schedules: []TickSchedule{paused}, LastClosed: closed(enums.WORKFLOW_EXECUTION_STATUS_FAILED)},
			state:  pipeline.PipelineStatePaused,
			reason: []string{"paused", "Failed"},
		},
		"timed out last tick": {
			facts:  TickFacts{Schedules: []TickSchedule{live, paused}, LastClosed: closed(enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT)},
			state:  pipeline.PipelineStateFailed,
			reason: []string{"TimedOut"},
		},
		"terminated last tick is not a failure": {
			facts:  TickFacts{Schedules: []TickSchedule{live, paused}, LastClosed: terminated},
			state:  pipeline.PipelineStateOK,
			reason: []string{"Terminated", "2026-01-02T03:04:05Z", "operator", "cleanup", "weekend"},
		},
	} {
		name, tc := name, tc
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := JudgeTicks(tc.facts)
			if got.State != tc.state {
				t.Fatalf("state = %q (%s), want %q", got.State, got.Reason, tc.state)
			}
			if !slices.Equal(got.End, tc.end) {
				t.Errorf("end = %+v, want %+v", got.End, tc.end)
			}
			for _, want := range tc.reason {
				if !strings.Contains(got.Reason, want) {
					t.Errorf("reason = %q, want it to name %q", got.Reason, want)
				}
			}
		})
	}
}
