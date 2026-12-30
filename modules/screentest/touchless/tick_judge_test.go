// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package touchless

import (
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
		return []RunningTick{{WorkflowID: "tick-2", Attempt: 1}, {WorkflowID: "tick-3", Attempt: 2, FailedCause: cause}}
	}

	for name, tc := range map[string]struct {
		facts  TickFacts
		state  pipeline.PipelineState
		reason []string
	}{
		"nothing schedules it": {},
		"replay error outranks a pause": {
			facts: TickFacts{
				Schedules: []TickSchedule{paused},
				Running:   stuck(enums.WORKFLOW_TASK_FAILED_CAUSE_NON_DETERMINISTIC_ERROR),
			},
			state:  pipeline.PipelineStateFailed,
			reason: []string{"tick-3", "replay error"},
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
			state, reason := JudgeTicks(tc.facts)
			if state != tc.state {
				t.Fatalf("state = %q (%s), want %q", state, reason, tc.state)
			}
			for _, want := range tc.reason {
				if !strings.Contains(reason, want) {
					t.Errorf("reason = %q, want it to name %q", reason, want)
				}
			}
		})
	}
}
