// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jira

import (
	"testing"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// A poller run recorded before jira.sm.legacy registrations were scoped ran
// the query as written, with no service desk or request type lookup first.
func TestStartWorkflowWhenSearchReplaysPreScopeHistory(t *testing.T) {
	const (
		workflowName = "jira-start-workflow-when-pre-scope-replay"
		taskQueue    = "jira-start-workflow-when-replay"
	)
	opts := &startWorkflowWhenOpts{ConnectionName: "test", Query: "status = Open", ServiceDeskID: "35", RequestTypeID: "69"}

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(
		func(ctx workflow.Context) error {
			_, err := startWorkflowWhenSearch(ctx, opts)
			return err
		},
		workflow.RegisterOptions{Name: workflowName},
	)

	history := &historypb.History{Events: []*historypb.HistoryEvent{
		{
			EventId:   1,
			EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
				WorkflowType: &commonpb.WorkflowType{Name: workflowName},
				TaskQueue:    &taskqueuepb.TaskQueue{Name: taskQueue},
			}},
		},
		jiraStatusReplayWorkflowTaskScheduledEvent(2),
		jiraStatusReplayWorkflowTaskStartedEvent(3),
		jiraStatusReplayWorkflowTaskCompletedEvent(4, 2, 3),
		jiraStatusReplayActivityTaskScheduledEvent(t, 5, 4, taskQueue, ModuleName+"/"+ActivitySearchMultiple, searchWorkItemsArgs{
			Connection: &Connection{Name: opts.ConnectionName},
			JQL:        opts.Query,
		}),
		jiraStatusReplayActivityTaskStartedEvent(6, 5),
		jiraStatusReplayActivityTaskCompletedEvent(t, 7, 5, 6, &searchWorkItemsResult{}),
		jiraStatusReplayWorkflowTaskScheduledEvent(8),
		jiraStatusReplayWorkflowTaskStartedEvent(9),
		jiraStatusReplayWorkflowTaskCompletedEvent(10, 8, 9),
		{
			EventId:   11,
			EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{
				WorkflowTaskCompletedEventId: 10,
			}},
		},
	}}

	if err := replayer.ReplayWorkflowHistory(
		temporallog.NewStructuredLogger(slogt.New(t)),
		history,
	); err != nil {
		t.Fatalf("replaying pre-scope poller history: %v", err)
	}
}
