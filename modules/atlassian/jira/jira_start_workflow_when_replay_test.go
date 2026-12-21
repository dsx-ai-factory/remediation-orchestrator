// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package jira

import (
	"testing"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/third_party/starlark-go/starlark"
)

// A poller run recorded before this change ran each registration's query as
// written: with no service desk or request type lookup first, and with a
// blank query sent to Jira. Those runs still replay through the filter.
func TestStartWorkflowWhenFilterReplaysEarlierHistory(t *testing.T) {
	tests := []struct {
		name string
		opts startWorkflowWhenOpts
	}{
		{
			name: "a jira.sm.legacy query from before the scope",
			opts: startWorkflowWhenOpts{ConnectionName: "test", Query: "status = Open", ServiceDeskID: "35", RequestTypeID: "69"},
		},
		{
			name: "a blank jira.open() query",
			opts: startWorkflowWhenOpts{ConnectionName: "test", Query: "   "},
		},
		{
			name: "a blank jira.sm.legacy query from before the scope",
			opts: startWorkflowWhenOpts{ConnectionName: "test", Query: "   ", ServiceDeskID: "35", RequestTypeID: "69"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replayFilterHistory(t, tt.opts)
		})
	}
}

// replayFilterHistory replays a poller run whose one registration ran its
// query as written and found nothing.
func replayFilterHistory(t *testing.T, opts startWorkflowWhenOpts) {
	t.Helper()
	const (
		workflowName = "jira-start-workflow-when-replay"
		taskQueue    = "jira-start-workflow-when-replay"
	)
	entrypoint := queryRegistration(t, opts)

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(
		func(ctx workflow.Context) error {
			_, err := (&Module{}).startWorkflowWhenFilter(ctx, core.EntrypointFilterArgs{Entrypoints: []*scriptrt.Entrypoint{entrypoint}})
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
		t.Fatalf("replaying poller history: %v", err)
	}
}

// queryRegistration registers a start_workflow_when callback with opts, as
// connection.start_workflow_when does.
func queryRegistration(t *testing.T, opts startWorkflowWhenOpts) *scriptrt.Entrypoint {
	t.Helper()
	session, err := scriptrt.NewRuntime(slogt.New(t)).LoadScript(&scriptrt.Script{
		ID:       uuid.New(),
		Name:     "triggers.star",
		Contents: "def on_item(item):\n    pass\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	callback, err := session.GetGlobal("on_item")
	if err != nil {
		t.Fatal(err)
	}
	fn, ok := callback.(*starlark.Function)
	if !ok {
		t.Fatalf("on_item has type %T, want *starlark.Function", callback)
	}
	wf, err := session.RegisterWorkflow(fn, nil, nil, nil, nil, 5, nil)
	if err != nil {
		t.Fatal(err)
	}
	entrypoint, err := session.RegisterEntrypoint(wf, "on_item", scriptrt.EntrypointTypeOnJiraRequestQuery, nil, map[string]any{"opts": opts})
	if err != nil {
		t.Fatal(err)
	}
	return entrypoint
}
