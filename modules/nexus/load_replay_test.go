// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"fmt"
	"slices"
	"testing"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
)

func TestLoadedModuleReplaysRecordedMethodsWithoutService(t *testing.T) {
	const name = "nexus-module-load-replay"
	recorded := nexusdiscovery.Description{ProtocolVersion: 1, Service: testService, Methods: []string{"recorded_method"}}
	payloads := func(value any) *commonpb.Payloads {
		p, err := converter.GetDefaultDataConverter().ToPayloads(value)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	events := []*historypb.HistoryEvent{
		{EventId: 1, EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED, Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{WorkflowType: &commonpb.WorkflowType{Name: name}, TaskQueue: &taskqueuepb.TaskQueue{Name: name}}}},
		{EventId: 2, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED},
		{EventId: 3, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED},
		{EventId: 4, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED, Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{ScheduledEventId: 2, StartedEventId: 3}}},
		{EventId: 5, EventType: enumspb.EVENT_TYPE_MARKER_RECORDED, Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{MarkerName: "SideEffect", WorkflowTaskCompletedEventId: 4, Details: map[string]*commonpb.Payloads{"side-effect-id": payloads(1), "data": payloads(recorded)}}}},
		{EventId: 6, EventType: enumspb.EVENT_TYPE_MARKER_RECORDED, Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{MarkerName: "SideEffect", WorkflowTaskCompletedEventId: 4, Details: map[string]*commonpb.Payloads{"side-effect-id": payloads(2), "data": payloads(recorded)}}}},
		{EventId: 7, EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED, Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{WorkflowTaskCompletedEventId: 4}}},
	}
	completed := false
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		// A flush or replacement worker may expose a different current interface.
		// Replay must retain the original methods without consulting that state.
		m := &Module{descriptions: map[nexuslifecycle.Service]nexusdiscovery.Description{
			{Endpoint: testEndpoint, Name: testService}: {ProtocolVersion: 1, Service: testService, Methods: []string{"new_method"}},
		}}
		for range 2 {
			d, err := m.description(ctx, nexuslifecycle.Service{Endpoint: testEndpoint, Name: testService}, nexusdiscovery.LookupResult{})
			if err != nil {
				return err
			}
			if !slices.Equal(d.Methods, recorded.Methods) || d.OperationLabel("new_method") != nexusdiscovery.UnknownOperation {
				return fmt.Errorf("replayed description=%+v", d)
			}
		}
		completed = true
		return nil
	}, workflow.RegisterOptions{Name: name})
	if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), &historypb.History{Events: events}); err != nil {
		t.Fatal(err)
	}
	if !completed {
		t.Fatal("replay did not recover loaded interface")
	}
}
