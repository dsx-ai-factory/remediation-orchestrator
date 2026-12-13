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
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestSlurmSyncWorkloadReplay(t *testing.T) {
	for _, kind := range []string{"legacy", "off", "on", "refresh failure", "poll failure", "bad topology"} {
		t.Run(kind, func(t *testing.T) {
			f := newSyncFixture(t)
			h := newWorkloadHistory(t)
			h.version("slurm_GetScontrolNode_useTargetedLogic", 2)
			h.version("ssh_resolve_host_address_use_teleport", 1)
			h.version("ssh_use_teleport_config", 1)
			h.effect(false)
			h.activity("noderegistry/get_node_by_id", map[string]any{"DatacenterNode": f.registry.Nodes[0]}, nil)
			h.activity("slurm/sync_cluster_direct", struct{}{}, nil)
			h.version(slurmRecordSeenFromSyncVersion, 1)
			h.activity("slurm/record_seen_nodes_from_sync", recordSeenNodesFromSyncResult{}, nil)
			if kind == "bad topology" {
				h.effect("not a boolean")
			} else {
				h.effect(false)
				h.version(slurmCallbackCandidatePaginationVersion, 1)
				h.version(slurmCallbackActivityBatchingVersion, 1)
				h.activity("slurm/get_drained_nodes", getDrainedNodesResult{}, nil)
				if kind == "poll failure" {
					h.activity("slurm/get_reserved_nodes", nil, temporal.NewNonRetryableApplicationError("poll failed", "poll", nil))
				} else {
					h.activity("slurm/get_reserved_nodes", getReservedNodesResult{}, nil)
				}
				if kind != "legacy" {
					h.version("slurm_workload_sync", 1)
					h.effect(workloadSettings{Enabled: kind != "off", Interval: time.Minute, ControlTag: "control-host"})
					if kind != "off" {
						timer := h.timer(time.Minute)
						h.effect(false)
						var err error
						if kind == "refresh failure" {
							err = temporal.NewApplicationError("unavailable", "refresh")
						}
						h.activity("slurm/refresh_workload", struct{}{}, err)
						h.cancelTimer(timer)
					}
				}
			}
			f.sm.workloadSyncEnabled, f.sm.syncInterval, f.sm.scontrolNodeTag = kind == "legacy" || kind == "off", time.Hour, "control-host"
			h.replay(func(ctx workflow.Context) error {
				err := f.sm.syncNodesTableFromSlurm(tenantcontext.WithTenantUUID(ctx, f.id.String()))
				if (err != nil) != (kind == "poll failure" || kind == "bad topology") {
					t.Errorf("sync error: %v", err)
				}
				return nil
			})
		})
	}
}

func TestInspectNodeWorkloadReplay(t *testing.T) {
	for _, kind := range []string{"off", "ready", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			f := newInspection(t)
			f.sm.workloadSyncEnabled = kind == "off"
			f.sm.syncInterval = time.Hour
			w := workertest.NewRecordingWorker()
			f.sm.registerWorkloadActivities(w, "")
			for _, name := range []string{"slurm/refresh_workload", "slurm/workload_cutoff", "slurm/poll_workload", "slurm/inspect_local_workload"} {
				if w.Activities[name] == nil {
					t.Fatalf("unregistered %s", name)
				}
			}
			if w.Activities["slurm/inspect_scheduler_workload"] != nil {
				t.Error("registered the per-inspection controller read")
			}
			h := newWorkloadHistory(t)
			h.effect(workloadSettings{Enabled: kind != "off", Interval: time.Minute})
			if kind != "off" {
				wait := h.timer(2 * time.Minute)
				h.activity("slurm/workload_cutoff", workloadCutoffResult{Cutoff: f.cutoff}, nil)
				if kind == "timeout" {
					h.activity("slurm/poll_workload", nil, temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_SCHEDULE_TO_CLOSE, nil))
				} else {
					readAt := f.cutoff.Add(time.Second)
					f.scheduler.ReadAt = &readAt
					h.activity("slurm/poll_workload", f.scheduler, nil)
				}
				h.cancelTimer(wait)
			}
			probe := h.timer(2 * time.Minute)
			h.version("ssh_use_teleport_config", 1)
			h.effect(false)
			h.activity("slurm/inspect_local_workload", f.local, nil)
			h.cancelTimer(probe)
			h.replay(func(ctx workflow.Context) error {
				got, err := f.inspect(ctx)
				if err != nil || got == nil || (got.Status == "CLEAR") != (kind == "ready") || !got.Local.Empty ||
					(got.Scheduler.ReadAt != nil) != (kind == "ready") {
					t.Errorf("replay: %+v, %v", got, err)
				}
				return err
			})
		})
	}
}

// Pin the command sequence independently of the current workflow code.
type workloadHistory struct {
	t                  *testing.T
	h                  historypb.History
	completed, effects int64
}

func newWorkloadHistory(t *testing.T) *workloadHistory {
	h := &workloadHistory{t: t}
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
			WorkflowType: &commonpb.WorkflowType{Name: "workload"}, TaskQueue: &taskqueuepb.TaskQueue{Name: "test"},
		}},
	})
	h.task()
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
	h.h.Events = append(h.h.Events, e)
	return e.EventId
}

func (h *workloadHistory) task() {
	scheduled := h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
	})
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

func (h *workloadHistory) version(id string, v int) {
	h.marker("Version", map[string]*commonpb.Payloads{"change-id": h.payload(id), "version": h.payload(v)})
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_UPSERT_WORKFLOW_SEARCH_ATTRIBUTES,
		Attributes: &historypb.HistoryEvent_UpsertWorkflowSearchAttributesEventAttributes{UpsertWorkflowSearchAttributesEventAttributes: &historypb.UpsertWorkflowSearchAttributesEventAttributes{
			WorkflowTaskCompletedEventId: h.completed, SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
				"TemporalChangeVersion": h.payload([]string{fmt.Sprintf("%s-%d", id, v)}).Payloads[0],
			}},
		}},
	})
}

func (h *workloadHistory) effect(data any) {
	h.effects++
	h.marker("SideEffect", map[string]*commonpb.Payloads{"side-effect-id": h.payload(h.effects), "data": h.payload(data)})
}

func (h *workloadHistory) timer(duration time.Duration) int64 {
	return h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_TIMER_STARTED,
		Attributes: &historypb.HistoryEvent_TimerStartedEventAttributes{TimerStartedEventAttributes: &historypb.TimerStartedEventAttributes{
			TimerId: fmt.Sprint(len(h.h.Events) + 1), StartToFireTimeout: durationpb.New(duration), WorkflowTaskCompletedEventId: h.completed,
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

func (h *workloadHistory) activity(name string, result any, err error) {
	scheduled := h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
			ActivityId: fmt.Sprint(len(h.h.Events) + 1), ActivityType: &commonpb.ActivityType{Name: name}, WorkflowTaskCompletedEventId: h.completed,
			TaskQueue: &taskqueuepb.TaskQueue{Name: "test"}, StartToCloseTimeout: durationpb.New(time.Minute),
		}},
	})
	started := h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		Attributes: &historypb.HistoryEvent_ActivityTaskStartedEventAttributes{ActivityTaskStartedEventAttributes: &historypb.ActivityTaskStartedEventAttributes{ScheduledEventId: scheduled}},
	})
	if err != nil {
		h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_FAILED,
			Attributes: &historypb.HistoryEvent_ActivityTaskFailedEventAttributes{ActivityTaskFailedEventAttributes: &historypb.ActivityTaskFailedEventAttributes{
				ScheduledEventId: scheduled, StartedEventId: started, Failure: temporal.GetDefaultFailureConverter().ErrorToFailure(err),
			}},
		})
	} else {
		h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
			Attributes: &historypb.HistoryEvent_ActivityTaskCompletedEventAttributes{ActivityTaskCompletedEventAttributes: &historypb.ActivityTaskCompletedEventAttributes{
				ScheduledEventId: scheduled, StartedEventId: started, Result: h.payload(result),
			}},
		})
	}
	h.task()
}
