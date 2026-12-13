// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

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
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
)

func TestLocalWorkloadReplay(t *testing.T) {
	for _, tc := range []struct{ name, status, reason string }{
		{"ready", "EMPTY", ""},
		{"delayed busy", "BUSY", "populated_step"},
		{"delayed empty", "UNKNOWN", "timeout"},
		{"lookup timeout", "UNKNOWN", "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInspection(t)
			f.sm.noderegistry = f.registryModule
			h := newWorkloadHistory(t)
			timer := h.timer()
			lookup := h.schedule("noderegistry/list_nodes", time.Minute, 30*time.Minute)
			if tc.name == "lookup timeout" {
				h.expireDuringLookup(timer, lookup)
			} else {
				h.complete(lookup, noderegistry.ListNodesWithFiltersResult{Nodes: f.registry.Nodes, Total: 1}, 0)
				h.version("ssh_resolve_host_address_use_teleport")
				h.version("ssh_use_teleport_config")
				h.marker("SideEffect", map[string]*commonpb.Payloads{"side-effect-id": h.payload(1), "data": h.payload(false)})
				probe := h.schedule(localActivity, 2*time.Minute, 2*time.Minute)
				if tc.name == "delayed busy" {
					f.local = localResult(t, "v2\n7 batch 1\n"+systemdDone)
				}
				var delay time.Duration
				if tc.name != "ready" {
					// The activity finished in time. The workflow resumed late,
					// before the timer fired in the recorded history.
					h.now = h.now.Add(119 * time.Second)
					delay = 2 * time.Second
				}
				h.complete(probe, f.local, delay)
				h.cancelTimer(timer)
			}
			h.replay(func(ctx workflow.Context) error {
				got, err := f.inspect(ctx)
				if err != nil || got == nil || got.Status != tc.status || got.Reason != tc.reason {
					t.Errorf("replay: %+v, %v, want %s/%s", got, err, tc.status, tc.reason)
				}
				return err
			})
		})
	}
}

// Pin the command sequence independently of the current workflow code.
type workloadHistory struct {
	t         *testing.T
	h         historypb.History
	now       time.Time
	completed int64
}

func newWorkloadHistory(t *testing.T) *workloadHistory {
	h := &workloadHistory{t: t, now: time.Unix(1700000000, 0).UTC()}
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
			WorkflowType: &commonpb.WorkflowType{Name: "workload"}, TaskQueue: &taskqueuepb.TaskQueue{Name: "test"},
		}},
	})
	h.task(0)
	return h
}

func (h *workloadHistory) replay(fn func(workflow.Context) error) {
	h.t.Helper()
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{
			WorkflowTaskCompletedEventId: h.completed,
		}},
	})
	r := worker.NewWorkflowReplayer()
	r.RegisterWorkflowWithOptions(fn, workflow.RegisterOptions{Name: "workload"})
	if err := r.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(h.t)), &h.h); err != nil {
		h.t.Fatal(err)
	}
}

func (h *workloadHistory) payload(v any) *commonpb.Payloads {
	p, err := converter.GetDefaultDataConverter().ToPayloads(v)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *workloadHistory) add(e *historypb.HistoryEvent) int64 {
	e.EventId = int64(len(h.h.Events) + 1)
	e.EventTime = timestamppb.New(h.now)
	h.h.Events = append(h.h.Events, e)
	return e.EventId
}

func (h *workloadHistory) task(delay time.Duration) {
	scheduled := h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
	})
	h.now = h.now.Add(delay)
	started := h.add(&historypb.HistoryEvent{EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED})
	h.completed = h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{
			ScheduledEventId: scheduled, StartedEventId: started,
		}},
	})
}

func (h *workloadHistory) marker(name string, details map[string]*commonpb.Payloads) {
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
		Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
			MarkerName: name, WorkflowTaskCompletedEventId: h.completed, Details: details,
		}},
	})
}

func (h *workloadHistory) version(id string) {
	h.marker("Version", map[string]*commonpb.Payloads{"change-id": h.payload(id), "version": h.payload(1)})
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_UPSERT_WORKFLOW_SEARCH_ATTRIBUTES,
		Attributes: &historypb.HistoryEvent_UpsertWorkflowSearchAttributesEventAttributes{UpsertWorkflowSearchAttributesEventAttributes: &historypb.UpsertWorkflowSearchAttributesEventAttributes{
			WorkflowTaskCompletedEventId: h.completed, SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
				"TemporalChangeVersion": h.payload([]string{id + "-1"}).Payloads[0],
			}},
		}},
	})
}

func (h *workloadHistory) timer() int64 {
	return h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_TIMER_STARTED,
		Attributes: &historypb.HistoryEvent_TimerStartedEventAttributes{TimerStartedEventAttributes: &historypb.TimerStartedEventAttributes{
			TimerId: fmt.Sprint(len(h.h.Events) + 1), StartToFireTimeout: durationpb.New(2 * time.Minute), WorkflowTaskCompletedEventId: h.completed,
		}},
	})
}

func (h *workloadHistory) cancelTimer(id int64) {
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_TIMER_CANCELED,
		Attributes: &historypb.HistoryEvent_TimerCanceledEventAttributes{TimerCanceledEventAttributes: &historypb.TimerCanceledEventAttributes{
			TimerId: fmt.Sprint(id), StartedEventId: id, WorkflowTaskCompletedEventId: h.completed,
		}},
	})
}

func (h *workloadHistory) expireDuringLookup(timer, lookup int64) {
	h.now = h.now.Add(2 * time.Minute)
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_TIMER_FIRED,
		Attributes: &historypb.HistoryEvent_TimerFiredEventAttributes{TimerFiredEventAttributes: &historypb.TimerFiredEventAttributes{
			TimerId: fmt.Sprint(timer), StartedEventId: timer,
		}},
	})
	h.task(0)
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_CANCEL_REQUESTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCancelRequestedEventAttributes{ActivityTaskCancelRequestedEventAttributes: &historypb.ActivityTaskCancelRequestedEventAttributes{
			ScheduledEventId: lookup, WorkflowTaskCompletedEventId: h.completed,
		}},
	})
}

func (h *workloadHistory) schedule(name string, startToClose, scheduleToClose time.Duration) int64 {
	return h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
			ActivityId: fmt.Sprint(len(h.h.Events) + 1), ActivityType: &commonpb.ActivityType{Name: name}, WorkflowTaskCompletedEventId: h.completed,
			TaskQueue:              &taskqueuepb.TaskQueue{Name: "test"},
			StartToCloseTimeout:    durationpb.New(startToClose),
			ScheduleToCloseTimeout: durationpb.New(scheduleToClose),
		}},
	})
}

func (h *workloadHistory) complete(scheduled int64, result any, delay time.Duration) {
	started := h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: scheduled}},
	})
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
			ScheduledEventId: scheduled, StartedEventId: started, Result: h.payload(result),
		}},
	})
	h.task(delay)
}
