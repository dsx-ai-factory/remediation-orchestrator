// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package moduleloader

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/converter"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
)

type recordedModuleConfigActivity struct {
	name   string
	input  any
	result any
}

func recordedModuleConfigHistory(t *testing.T, workflowName, configTOML string, activities ...recordedModuleConfigActivity) []byte {
	t.Helper()
	const queue = "config-replay"
	payloads := func(value any) *commonpb.Payloads {
		encoded, err := converter.GetDefaultDataConverter().ToPayloads(value)
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	history := &historypb.History{}
	add := func(eventType enumspb.EventType) *historypb.HistoryEvent {
		event := &historypb.HistoryEvent{EventId: int64(len(history.Events) + 1), EventType: eventType}
		history.Events = append(history.Events, event)
		return event
	}
	started := add(enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED)
	started.Attributes = &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
		WorkflowType: &commonpb.WorkflowType{Name: workflowName}, TaskQueue: &taskqueuepb.TaskQueue{Name: queue},
	}}
	task := func() int64 {
		scheduled := add(enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED)
		scheduled.Attributes = &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}}
		started := add(enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED)
		completed := add(enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED)
		completed.Attributes = &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{ScheduledEventId: scheduled.EventId, StartedEventId: started.EventId}}
		return completed.EventId
	}
	taskID := task()
	activity := func(name string, input, result any) {
		scheduled := add(enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED)
		scheduled.Attributes = &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
			ActivityId: fmt.Sprint(scheduled.EventId), ActivityType: &commonpb.ActivityType{Name: name}, TaskQueue: &taskqueuepb.TaskQueue{Name: queue},
			Input: payloads(input), StartToCloseTimeout: durationpb.New(time.Minute), ScheduleToCloseTimeout: durationpb.New(30 * time.Minute), WorkflowTaskCompletedEventId: taskID,
			RetryPolicy: &commonpb.RetryPolicy{InitialInterval: durationpb.New(5 * time.Second), BackoffCoefficient: 1.8, MaximumInterval: durationpb.New(10 * time.Minute)},
		}}
		started := add(enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED)
		started.Attributes = &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: scheduled.EventId}}
		completed := add(enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED)
		completed.Attributes = &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{ScheduledEventId: scheduled.EventId, StartedEventId: started.EventId, Result: payloads(result)}}
		taskID = task()
	}
	activity(DynamicConfigActivityName, dynamicConfigActivityArgs{TenantID: tenant.DefaultTenantID}, dynamicConfigActivityResult{ConfigTOML: configTOML})
	if len(activities) > 0 {
		for _, call := range activities {
			activity(call.name, call.input, call.result)
		}
	} else {
		timer := add(enumspb.EVENT_TYPE_TIMER_STARTED)
		timer.Attributes = &historypb.HistoryEvent_TimerStartedEventAttributes{TimerStartedEventAttributes: &historypb.TimerStartedEventAttributes{TimerId: fmt.Sprint(timer.EventId), StartToFireTimeout: durationpb.New(time.Second), WorkflowTaskCompletedEventId: taskID}}
		fired := add(enumspb.EVENT_TYPE_TIMER_FIRED)
		fired.Attributes = &historypb.HistoryEvent_TimerFiredEventAttributes{TimerFiredEventAttributes: &historypb.TimerFiredEventAttributes{TimerId: fmt.Sprint(timer.EventId), StartedEventId: timer.EventId}}
		taskID = task()
	}
	completed := add(enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED)
	completed.Attributes = &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{WorkflowTaskCompletedEventId: taskID, Result: payloads(nil)}}
	serialized, err := protojson.Marshal(history)
	if err != nil {
		t.Fatal(err)
	}
	// Canonicalize JSON whitespace/key order so the byte digest is stable across
	// binaries. This is the same serialized fixture for target and changed source.
	var document any
	if decodeErr := json.Unmarshal(serialized, &document); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	serialized, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return serialized
}
