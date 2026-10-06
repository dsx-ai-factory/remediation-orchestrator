// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package nico

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	taskqueuepb "go.temporal.io/api/taskqueue/v1"
	"go.temporal.io/sdk/converter"
	temporallog "go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporalutil"
)

// The first workflow task recorded the binding's route, then scheduled a NICo
// activity. After its result, the workflow waited on a timer across another
// workflow task. A worker restarting during that wait must use the marker.
func TestNICoBindingReplaysWaitingWorkflowAfterRouteChanges(t *testing.T) {
	for _, change := range []string{"rename", "remove"} {
		t.Run(change, func(t *testing.T) {
			const workflowName = "nico-route-replay"
			mod := newRoutingModule(t)
			original := mod.listMachinesActFn
			var calls []ListMachinesArgs
			mod.listMachinesActFn = func(ctx workflow.Context, args ListMachinesArgs, options ...temporalutil.ActivityOption) temporalutil.Future[ListMachinesResult] {
				calls = append(calls, args)
				return original(ctx, args, options...)
			}
			if change == "rename" {
				mod.activities.halls[0].cluster = "dh-renamed"
			} else {
				mod.activities.halls = mod.activities.halls[1:]
			}
			rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("nico", mod)))
			replayer := worker.NewWorkflowReplayer()
			replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
				session, err := rt.LoadScript(&scriptrt.Script{Name: "route.star", Contents: `def main():
    return nico.list_machines("dh-direct", site_id="caller-site")
`}, scriptrt.WithWorkflowContext(ctx))
				if err != nil {
					return err
				}
				main, err := session.GetGlobal("main")
				if err != nil {
					return err
				}
				if _, err := session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx)); err != nil {
					return err
				}
				return workflow.Sleep(ctx, time.Minute)
			}, workflow.RegisterOptions{Name: workflowName})

			if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), nicoWaitingHistory(t, workflowName)); err != nil {
				t.Fatalf("replay after %s: %v", change, err)
			}
			want := ListMachinesArgs{DataHall: "dh-direct", SiteID: "caller-site"}
			if len(calls) != 1 || calls[0] != want {
				t.Fatalf("binding activity args = %+v, want exactly one %+v", calls, want)
			}

			// A recorded decision does not restore an endpoint for new calls.
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			err := runRoutingScript(t, mod, env, `nico.list_machines("dh-direct")`)
			if err == nil || !strings.Contains(err.Error(), `unknown data hall "dh-direct"`) {
				t.Fatalf("new call after %s: %v, want route rejection", change, err)
			}
		})
	}
}

func TestNICoUnknownRouteReplaysOriginalRejection(t *testing.T) {
	const workflowName = "nico-unknown-route-replay"
	mod := newRoutingModule(t)
	// A route which was unknown at decision time now exists. Replay must not
	// turn the old synchronous rejection into a scheduled activity.
	mod.activities.halls[0].cluster = "dh99"
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(scriptrt.WithModule("nico", mod)))
	observedRejection := false
	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
		session, err := rt.LoadScript(&scriptrt.Script{Name: "unknown.star", Contents: `def main():
    return nico.list_machines("dh99")
`}, scriptrt.WithWorkflowContext(ctx))
		if err != nil {
			return err
		}
		main, err := session.GetGlobal("main")
		if err != nil {
			return err
		}
		_, err = session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(ctx))
		if err == nil || !strings.Contains(err.Error(), `unknown data hall "dh99" (configured: dh-direct, dh2-agent)`) {
			return fmt.Errorf("original rejection changed: %v", err)
		}
		observedRejection = true
		return nil
	}, workflow.RegisterOptions{Name: workflowName})
	if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), nicoUnknownHistory(t, workflowName)); err != nil {
		t.Fatalf("replay rejected route: %v", err)
	}
	if !observedRejection {
		t.Fatal("replay did not execute the rejected Starlark binding")
	}
}

func nicoPayloads(t *testing.T, values ...any) *commonpb.Payloads {
	t.Helper()
	p, err := converter.GetDefaultDataConverter().ToPayloads(values...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func nicoReplayStart(name string) *historypb.HistoryEvent {
	return &historypb.HistoryEvent{
		EventId: 1, EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
			WorkflowType: &commonpb.WorkflowType{Name: name}, TaskQueue: &taskqueuepb.TaskQueue{Name: "nico-replay"},
		}},
	}
}

func nicoWorkflowTask(scheduled, started, completed int64) []*historypb.HistoryEvent {
	return []*historypb.HistoryEvent{
		{
			EventId: scheduled, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
			Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
		},
		{EventId: started, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED},
		{
			EventId: completed, EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
			Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{
				ScheduledEventId: scheduled, StartedEventId: started,
			}},
		},
	}
}

func nicoRouteMarker(t *testing.T, completed int64, decision dataHallDecision) *historypb.HistoryEvent {
	t.Helper()
	return &historypb.HistoryEvent{
		EventId: completed + 1, EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
		Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
			MarkerName: "SideEffect", WorkflowTaskCompletedEventId: completed,
			Details: map[string]*commonpb.Payloads{
				"side-effect-id": nicoPayloads(t, int64(1)), "data": nicoPayloads(t, decision),
			},
		}},
	}
}

func nicoWaitingHistory(t *testing.T, name string) *historypb.History {
	t.Helper()
	events := []*historypb.HistoryEvent{nicoReplayStart(name)}
	events = append(events, nicoWorkflowTask(2, 3, 4)...)
	events = append(events, nicoRouteMarker(t, 4, dataHallDecision{Cluster: "dh-direct"}))
	events = append(events, &historypb.HistoryEvent{
		EventId: 6, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
			ActivityId: "6", ActivityType: &commonpb.ActivityType{Name: "nico/list_machines"},
			TaskQueue: &taskqueuepb.TaskQueue{Name: "nico-replay"}, Input: nicoPayloads(t, ListMachinesArgs{DataHall: "dh-direct", SiteID: "caller-site"}),
			StartToCloseTimeout: durationpb.New(time.Minute), ScheduleToCloseTimeout: durationpb.New(30 * time.Minute),
			WorkflowTaskCompletedEventId: 4,
		}},
	},
		&historypb.HistoryEvent{
			EventId: 7, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
			Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: 6}},
		},
		&historypb.HistoryEvent{
			EventId: 8, EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
			Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
				ScheduledEventId: 6, StartedEventId: 7, Result: nicoPayloads(t, &ListMachinesResult{Success: true, Cluster: "dh-direct"}),
			}},
		})
	events = append(events, nicoWorkflowTask(9, 10, 11)...)
	events = append(events, &historypb.HistoryEvent{
		EventId: 12, EventType: enumspb.EVENT_TYPE_TIMER_STARTED,
		Attributes: &historypb.HistoryEvent_TimerStartedEventAttributes{TimerStartedEventAttributes: &historypb.TimerStartedEventAttributes{
			TimerId: "12", StartToFireTimeout: durationpb.New(time.Minute), WorkflowTaskCompletedEventId: 11,
		}},
	})
	return &historypb.History{Events: events}
}

func nicoUnknownHistory(t *testing.T, name string) *historypb.History {
	t.Helper()
	events := []*historypb.HistoryEvent{nicoReplayStart(name)}
	events = append(events, nicoWorkflowTask(2, 3, 4)...)
	events = append(events, nicoRouteMarker(t, 4, dataHallDecision{Error: `unknown data hall "dh99" (configured: dh-direct, dh2-agent)`}),
		&historypb.HistoryEvent{
			EventId: 6, EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
			Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{WorkflowTaskCompletedEventId: 4}},
		})
	return &historypb.History{Events: events}
}
