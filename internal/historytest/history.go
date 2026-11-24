// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package historytest builds serialized Temporal histories without a server.
package historytest

import (
	"fmt"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Builder centralizes SDK marker keys and event references for replay fixtures.
type Builder struct {
	t             testing.TB
	history       *historypb.History
	taskQueue     string
	taskCompleted int64
	sideEffectID  int64
	now           time.Time
}

// Option configures the recorded workflow start.
type Option func(*historypb.WorkflowExecutionStartedEventAttributes)

// WithOriginalRunID keeps run-derived arguments stable during replay.
func WithOriginalRunID(runID string) Option {
	return func(start *historypb.WorkflowExecutionStartedEventAttributes) { start.OriginalExecutionRunId = runID }
}

// New records a workflow start and its first completed workflow task.
func New(t testing.TB, workflowName, taskQueue string, opts ...Option) *Builder {
	t.Helper()
	start := &historypb.WorkflowExecutionStartedEventAttributes{
		WorkflowType: &commonpb.WorkflowType{Name: workflowName},
		TaskQueue:    &taskqueuepb.TaskQueue{Name: taskQueue},
	}
	for _, opt := range opts {
		opt(start)
	}
	b := &Builder{t: t, taskQueue: taskQueue, history: &historypb.History{}, now: time.Unix(0, 0).UTC()}
	b.history.Events = append(b.history.Events, &historypb.HistoryEvent{
		EventId: 1, EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED, EventTime: timestamppb.New(b.now),
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: start},
	})
	b.WorkflowTask()
	return b
}

func (b *Builder) nextID() int64 { return int64(len(b.history.Events) + 1) }

func (b *Builder) payloads(values ...any) *commonpb.Payloads {
	b.t.Helper()
	payloads, err := converter.GetDefaultDataConverter().ToPayloads(values...)
	if err != nil {
		b.t.Fatalf("encoding history payload: %v", err)
	}
	return payloads
}

// WorkflowTask records the boundary after activity or timer completion.
func (b *Builder) WorkflowTask() {
	id := b.nextID()
	b.history.Events = append(b.history.Events,
		&historypb.HistoryEvent{
			EventId: id, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
			Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
		},
		// Temporal advances workflow.Now from the workflow-task start timestamp.
		&historypb.HistoryEvent{EventId: id + 1, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED, EventTime: timestamppb.New(b.now)},
		&historypb.HistoryEvent{
			EventId: id + 2, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
			Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{ScheduledEventId: id, StartedEventId: id + 1}},
		},
	)
	b.taskCompleted = id + 2
}

// Version records the SDK marker and its search-attribute command together.
func (b *Builder) Version(changeID string, version workflow.Version) {
	id := b.nextID()
	b.history.Events = append(b.history.Events,
		&historypb.HistoryEvent{
			EventId: id, EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
			Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
				MarkerName: "Version", WorkflowTaskCompletedEventId: b.taskCompleted,
				Details: map[string]*commonpb.Payloads{"change-id": b.payloads(changeID), "version": b.payloads(version)},
			}},
		},
		&historypb.HistoryEvent{
			EventId: id + 1, EventType: enumspb.EVENT_TYPE_UPSERT_WORKFLOW_SEARCH_ATTRIBUTES,
			Attributes: &historypb.HistoryEvent_UpsertWorkflowSearchAttributesEventAttributes{UpsertWorkflowSearchAttributesEventAttributes: &historypb.UpsertWorkflowSearchAttributesEventAttributes{
				WorkflowTaskCompletedEventId: b.taskCompleted,
				SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
					"TemporalChangeVersion": b.payloads([]string{fmt.Sprintf("%s-%d", changeID, version)}).Payloads[0],
				}},
			}},
		},
	)
}

// SideEffect assigns SDK side-effect IDs in recorded order.
func (b *Builder) SideEffect(value any) {
	b.sideEffectID++
	b.history.Events = append(b.history.Events, &historypb.HistoryEvent{
		EventId: b.nextID(), EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
		Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
			MarkerName: "SideEffect", WorkflowTaskCompletedEventId: b.taskCompleted,
			Details: map[string]*commonpb.Payloads{"side-effect-id": b.payloads(b.sideEffectID), "data": b.payloads(value)},
		}},
	})
}

func (b *Builder) activityStarted(name string, input any) int64 {
	id := b.nextID()
	b.history.Events = append(b.history.Events,
		&historypb.HistoryEvent{
			EventId: id, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
			Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId: fmt.Sprint(id), ActivityType: &commonpb.ActivityType{Name: name},
				TaskQueue: &taskqueuepb.TaskQueue{Name: b.taskQueue}, Input: b.payloads(input),
				StartToCloseTimeout: durationpb.New(time.Hour), WorkflowTaskCompletedEventId: b.taskCompleted,
				RetryPolicy: &commonpb.RetryPolicy{InitialInterval: durationpb.New(time.Second), BackoffCoefficient: 2, MaximumInterval: durationpb.New(100 * time.Second), MaximumAttempts: 1},
			}},
		},
		&historypb.HistoryEvent{
			EventId: id + 1, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
			Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: id}},
		},
	)
	return id
}

// Activity records a single successful activity and its following workflow task.
func (b *Builder) Activity(name string, input, result any) {
	id := b.activityStarted(name, input)
	b.history.Events = append(b.history.Events, &historypb.HistoryEvent{
		EventId: id + 2, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: id, StartedEventId: id + 1, Result: b.payloads(result)}},
	})
	b.WorkflowTask()
}

// ActivityFailed records a terminal activity failure without SDK activity retries.
func (b *Builder) ActivityFailed(name string, input any, err error) {
	id := b.activityStarted(name, input)
	b.history.Events = append(b.history.Events, &historypb.HistoryEvent{
		EventId: id + 2, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_FAILED,
		Attributes: &historypb.HistoryEvent_ActivityTaskFailedEventAttributes{ActivityTaskFailedEventAttributes: &historypb.ActivityTaskFailedEventAttributes{
			ScheduledEventId: id, StartedEventId: id + 1, RetryState: enumspb.RETRY_STATE_NON_RETRYABLE_FAILURE,
			Failure: temporal.GetDefaultFailureConverter().ErrorToFailure(err),
		}},
	})
	b.WorkflowTask()
}

// Timer records a fired timer followed by a completed workflow task.
func (b *Builder) Timer(delay time.Duration) {
	id := b.nextID()
	fired := b.now.Add(delay)
	b.history.Events = append(b.history.Events,
		&historypb.HistoryEvent{
			EventId: id, EventType: enumspb.EVENT_TYPE_TIMER_STARTED, EventTime: timestamppb.New(b.now),
			Attributes: &historypb.HistoryEvent_TimerStartedEventAttributes{TimerStartedEventAttributes: &historypb.TimerStartedEventAttributes{TimerId: fmt.Sprint(id), StartToFireTimeout: durationpb.New(delay), WorkflowTaskCompletedEventId: b.taskCompleted}},
		},
		&historypb.HistoryEvent{
			EventId: id + 1, EventType: enumspb.EVENT_TYPE_TIMER_FIRED, EventTime: timestamppb.New(fired),
			Attributes: &historypb.HistoryEvent_TimerFiredEventAttributes{TimerFiredEventAttributes: &historypb.TimerFiredEventAttributes{TimerId: fmt.Sprint(id), StartedEventId: id}},
		},
	)
	b.now = fired
	b.WorkflowTask()
}

// Build completes the workflow and round-trips its wire representation.
func (b *Builder) Build() *historypb.History {
	b.t.Helper()
	b.history.Events = append(b.history.Events, &historypb.HistoryEvent{
		EventId: b.nextID(), EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{WorkflowTaskCompletedEventId: b.taskCompleted}},
	})
	encoded, err := protojson.Marshal(b.history)
	if err != nil {
		b.t.Fatal(err)
	}
	var history historypb.History
	if err := protojson.Unmarshal(encoded, &history); err != nil {
		b.t.Fatal(err)
	}
	return &history
}

// Replay verifies fixture determinism using the real SDK replay boundary.
func Replay(t testing.TB, history *historypb.History, workflowName string, fn any) {
	t.Helper()
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(fn, workflow.RegisterOptions{Name: workflowName})
	if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), history); err != nil {
		t.Fatalf("replaying %s history: %v", workflowName, err)
	}
}
