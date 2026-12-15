// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package http

import (
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestHTTPDefaultRetryPolicyReplaysLegacyHistory(t *testing.T) {
	const (
		workflowName = "http-legacy-default-retry"
		taskQueue    = "http-replay"
	)
	timeout := temporalutil.Timeout{
		StartToClose:    150 * time.Second,
		ScheduleToClose: 4 * time.Minute,
	}
	m := &Module{
		postFn: temporalutil.NewExecuteActivityFunc[requestActivityArgs, Response]("http", "post", nil, timeout),
	}

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(
		func(ctx workflow.Context) error {
			_, err := m.Post(ctx, "https://example.invalid/tickets", "{}", map[string]string{}, "", "application/json", true)
			return err
		},
		workflow.RegisterOptions{Name: workflowName},
	)

	if err := replayer.ReplayWorkflowHistory(
		temporallog.NewStructuredLogger(slogt.New(t)),
		httpLegacyRetryHistory(t, workflowName, taskQueue),
	); err != nil {
		t.Fatalf("replaying HTTP history recorded before configurable retry policies: %v", err)
	}
}

func TestHTTPStarlarkPostReplaysLegacyHistory(t *testing.T) {
	const workflowName = "http-legacy-starlark-post"
	m, err := NewModule(nil, workertest.NewRecordingWorker())
	if err != nil {
		t.Fatal(err)
	}
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("http", m)))
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		session, err := rt.LoadScript(&scriptrt.Script{Name: "legacy.star", Contents: `def run():
    return http.post("https://example.invalid/tickets", body = "{}")`}, scriptrt.WithWorkflowContext(ctx))
		if err != nil {
			return err
		}
		fn, err := session.GetGlobal("run")
		if err != nil {
			return err
		}
		_, err = session.Execute(fn, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		return err
	}, workflow.RegisterOptions{Name: workflowName})
	if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), httpLegacyRetryHistory(t, workflowName, "http-replay")); err != nil {
		t.Fatalf("replaying legacy string POST through the public binding: %v", err)
	}
}

func httpLegacyRetryHistory(t *testing.T, workflowName, taskQueue string) *historypb.History {
	t.Helper()
	return &historypb.History{Events: []*historypb.HistoryEvent{
		{
			EventId:   1,
			EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
				WorkflowType: &commonpb.WorkflowType{Name: workflowName},
				TaskQueue:    &taskqueuepb.TaskQueue{Name: taskQueue},
			}},
		},
		httpReplayWorkflowTaskScheduledEvent(2),
		httpReplayWorkflowTaskStartedEvent(3),
		httpReplayWorkflowTaskCompletedEvent(4, 2, 3),
		{
			EventId:   5,
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
			Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId:   "5",
				ActivityType: &commonpb.ActivityType{Name: "http/post"},
				TaskQueue:    &taskqueuepb.TaskQueue{Name: taskQueue},
				Input: httpReplayPayloads(t, requestActivityArgs{
					URL:         "https://example.invalid/tickets",
					Headers:     map[string]string{},
					Body:        "{}",
					ContentType: "application/json",
				}),
				ScheduleToCloseTimeout:       durationpb.New(4 * time.Minute),
				StartToCloseTimeout:          durationpb.New(150 * time.Second),
				WorkflowTaskCompletedEventId: 4,
				RetryPolicy: &commonpb.RetryPolicy{
					InitialInterval:    durationpb.New(5 * time.Second),
					BackoffCoefficient: 1.8,
					MaximumInterval:    durationpb.New(10 * time.Minute),
				},
			}},
		},
		httpReplayActivityTaskStartedEvent(6, 5),
		httpReplayActivityTaskCompletedEvent(t, 7, 5, 6, &Response{StatusCode: 201, Body: "ok"}),
		httpReplayWorkflowTaskScheduledEvent(8),
		httpReplayWorkflowTaskStartedEvent(9),
		httpReplayWorkflowTaskCompletedEvent(10, 8, 9),
		{
			EventId:   11,
			EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{
				WorkflowTaskCompletedEventId: 10,
			}},
		},
	}}
}

func httpReplayPayloads(t *testing.T, values ...any) *commonpb.Payloads {
	t.Helper()
	payloads, err := converter.GetDefaultDataConverter().ToPayloads(values...)
	if err != nil {
		t.Fatalf("encoding replay payloads: %v", err)
	}
	return payloads
}

func httpReplayWorkflowTaskScheduledEvent(eventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{
			WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{},
		},
	}
}

func httpReplayWorkflowTaskStartedEvent(eventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED,
	}
}

func httpReplayWorkflowTaskCompletedEvent(eventID, scheduledEventID, startedEventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{
			ScheduledEventId: scheduledEventID,
			StartedEventId:   startedEventID,
		}},
	}
}

func httpReplayActivityTaskStartedEvent(eventID, scheduledEventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{
			ScheduledEventId: scheduledEventID,
		}},
	}
}

func httpReplayActivityTaskCompletedEvent(t *testing.T, eventID, scheduledEventID, startedEventID int64, result any) *historypb.HistoryEvent {
	t.Helper()
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
			ScheduledEventId: scheduledEventID,
			StartedEventId:   startedEventID,
			Result:           httpReplayPayloads(t, result),
		}},
	}
}
