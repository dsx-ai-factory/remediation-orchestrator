// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ssh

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
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

func TestVersionedBashReplaysLegacyActivityHistory(t *testing.T) {
	const (
		workflowName = "ssh-legacy-bash-replay"
		taskQueue    = "ssh-replay"
	)
	module := cancellationWorkflowTestModule()
	legacyArgs := bashActivityArgs{Host: "legacy.example", Script: "true"}
	currentArgs := legacyArgs
	currentArgs.KeepDescendantsAlive = true

	replayer := temporalworker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(
		func(ctx workflow.Context) error {
			_, err := module.executeVersionedBash(ctx, executeCommandCancellationVersion, legacyArgs, currentArgs)
			return err
		},
		workflow.RegisterOptions{Name: workflowName},
	)
	if err := replayer.ReplayWorkflowHistory(
		temporallog.NewStructuredLogger(slogt.New(t)),
		legacyBashHistory(t, workflowName, taskQueue, legacyArgs),
	); err != nil {
		t.Fatalf("replay legacy ssh/bash history: %v", err)
	}
}

func legacyBashHistory(t *testing.T, workflowName, taskQueue string, args bashActivityArgs) *historypb.History {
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
		sshReplayWorkflowTaskScheduledEvent(2),
		sshReplayWorkflowTaskStartedEvent(3),
		sshReplayWorkflowTaskCompletedEvent(4, 2, 3),
		{
			EventId:   5,
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
			Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
				ActivityId:                   "5",
				ActivityType:                 &commonpb.ActivityType{Name: "ssh/bash"},
				TaskQueue:                    &taskqueuepb.TaskQueue{Name: taskQueue},
				Input:                        sshReplayPayloads(t, args),
				ScheduleToCloseTimeout:       durationpb.New(time.Hour),
				StartToCloseTimeout:          durationpb.New(time.Minute),
				WorkflowTaskCompletedEventId: 4,
				HeartbeatTimeout:             nil,
				RetryPolicy: &commonpb.RetryPolicy{
					InitialInterval:    durationpb.New(temporalutil.DefaultRetryPolicy.InitialInterval),
					BackoffCoefficient: temporalutil.DefaultRetryPolicy.BackoffCoefficient,
					MaximumInterval:    durationpb.New(temporalutil.DefaultRetryPolicy.MaximumInterval),
				},
			}},
		},
		sshReplayActivityTaskStartedEvent(6, 5),
		sshReplayActivityTaskCompletedEvent(t, 7, 5, 6, &bashActivityResult{}),
		sshReplayWorkflowTaskScheduledEvent(8),
		sshReplayWorkflowTaskStartedEvent(9),
		sshReplayWorkflowTaskCompletedEvent(10, 8, 9),
		{
			EventId:   11,
			EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{
				WorkflowTaskCompletedEventId: 10,
			}},
		},
	}}
}

func sshReplayPayloads(t *testing.T, values ...any) *commonpb.Payloads {
	t.Helper()
	payloads, err := converter.GetDefaultDataConverter().ToPayloads(values...)
	if err != nil {
		t.Fatalf("encode SSH replay payloads: %v", err)
	}
	return payloads
}

func sshReplayWorkflowTaskScheduledEvent(eventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{
			WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{},
		},
	}
}

func sshReplayWorkflowTaskStartedEvent(eventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{EventId: eventID, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED}
}

func sshReplayWorkflowTaskCompletedEvent(eventID, scheduledEventID, startedEventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{
			ScheduledEventId: scheduledEventID,
			StartedEventId:   startedEventID,
		}},
	}
}

func sshReplayActivityTaskStartedEvent(eventID, scheduledEventID int64) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{
			ScheduledEventId: scheduledEventID,
		}},
	}
}

func sshReplayActivityTaskCompletedEvent(t *testing.T, eventID, scheduledEventID, startedEventID int64, result any) *historypb.HistoryEvent {
	t.Helper()
	return &historypb.HistoryEvent{
		EventId:   eventID,
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
			ScheduledEventId: scheduledEventID,
			StartedEventId:   startedEventID,
			Result:           sshReplayPayloads(t, result),
		}},
	}
}
