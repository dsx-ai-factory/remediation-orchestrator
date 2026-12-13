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
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestSlurmSyncWorkloadReplay(t *testing.T) {
	for _, kind := range []string{"legacy", "off", "on", "refresh failure", "poll failure", "bad topology", "delayed success", "lookup timeout"} {
		t.Run(kind, func(t *testing.T) {
			f := newSyncFixture(t)
			f.sm.noderegistry = f.registryModule
			h := newWorkloadHistory(t)
			h.version("slurm_GetScontrolNode_useTargetedLogic", 2)
			h.listNode(f.registry.Nodes[0])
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
					h.effect(workloadSettings{Enabled: kind != "off", Interval: 2 * time.Minute, ControlTag: "control-host"})
					if kind == "lookup timeout" {
						h.expireDuringLookup(h.timer(2 * time.Minute))
					} else if kind != "off" {
						timer := h.timer(2 * time.Minute)
						h.listNode(f.registry.Nodes[0])
						h.effect(false)
						switch kind {
						case "delayed success":
							h.delayedSuccess("slurm/refresh_workload", struct{}{})
						case "refresh failure":
							h.activity("slurm/refresh_workload", nil, temporal.NewApplicationError("unavailable", "refresh"))
						default:
							h.activity("slurm/refresh_workload", struct{}{}, nil)
						}
						h.cancelTimer(timer)
					}
				}
			}
			f.sm.workloadSyncEnabled, f.sm.syncInterval, f.sm.scontrolNodeTag = kind == "legacy" || kind == "off", time.Hour, "control-host"
			log := h.replay(func(ctx workflow.Context) error {
				err := f.sm.syncNodesTableFromSlurm(tenantcontext.WithTenantUUID(ctx, f.id.String()))
				if (err != nil) != (kind == "poll failure" || kind == "bad topology") {
					t.Errorf("sync error: %v", err)
				}
				return nil
			})
			if want := kind == "refresh failure" || kind == "lookup timeout"; log.refreshFailed != want {
				t.Errorf("refresh failure warning = %v, want %v", log.refreshFailed, want)
			}
		})
	}
}

func TestInspectNodeWorkloadReplay(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		read, empty  bool
	}{
		{"off", "UNKNOWN", false, true},
		{"ready", "CLEAR", true, true},
		{"timeout", "UNKNOWN", false, true},
		{"delayed scheduler busy", "BUSY", true, true},
		{"delayed scheduler clear", "UNKNOWN", false, true},
		{"delayed local busy", "BUSY", false, false},
		{"delayed local empty", "UNKNOWN", true, false},
		{"lookup timeout", "UNKNOWN", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInspection(t)
			f.sm.noderegistry = f.registryModule
			enabled := tc.name != "off" && tc.name != "delayed local busy"
			f.sm.workloadSyncEnabled = !enabled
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
			h.effect(workloadSettings{Enabled: enabled, Interval: time.Minute})
			if enabled {
				wait := h.timer(2 * time.Minute)
				h.activity("slurm/workload_cutoff", workloadCutoffResult{Cutoff: f.cutoff}, nil)
				if tc.name == "delayed scheduler busy" {
					f.scheduler = busyScheduler(t)
				}
				readAt := f.cutoff.Add(time.Second)
				f.scheduler.ReadAt = &readAt
				switch tc.name {
				case "timeout":
					h.activityTimeout("slurm/poll_workload")
				case "delayed scheduler busy", "delayed scheduler clear":
					h.delayedSuccess("slurm/poll_workload", f.scheduler)
				default:
					h.activity("slurm/poll_workload", f.scheduler, nil)
				}
				h.cancelTimer(wait)
			}
			probe := h.timer(2 * time.Minute)
			if tc.name == "lookup timeout" {
				h.expireDuringLookup(probe)
			} else {
				h.listNode(f.registry.Nodes[1])
				h.version("ssh_resolve_host_address_use_teleport", 1)
				h.version("ssh_use_teleport_config", 1)
				h.effect(false)
				switch tc.name {
				case "delayed local busy":
					h.delayedSuccess("slurm/inspect_local_workload", localResult(t, "v2\n7 batch 1\ndone\n"))
				case "delayed local empty":
					h.delayedSuccess("slurm/inspect_local_workload", f.local)
				default:
					h.activity("slurm/inspect_local_workload", f.local, nil)
				}
				h.cancelTimer(probe)
			}
			h.replay(func(ctx workflow.Context) error {
				got, err := f.inspect(ctx)
				if err != nil || got == nil {
					t.Errorf("replay: %+v, %v", got, err)
					return err
				}
				if got.Status != tc.status || got.Local.Empty != tc.empty || (got.Scheduler.ReadAt != nil) != tc.read {
					t.Errorf("status=%s scheduler=%+v local=%+v", got.Status, got.Scheduler, got.Local)
				}
				if (tc.name == "lookup timeout" || tc.name == "delayed local empty") && got.Local.Reason != "timeout" {
					t.Errorf("local: %+v", got.Local)
				}
				if (tc.name == "timeout" || tc.name == "delayed scheduler clear") && got.Scheduler.Reason != "timeout" {
					t.Errorf("scheduler: %+v", got.Scheduler)
				}
				return nil
			})
		})
	}
}

// Pin the command sequence independently of the current workflow code.
type workloadHistory struct {
	t                  *testing.T
	h                  historypb.History
	now                time.Time
	completed, effects int64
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

type workloadReplayLogger struct {
	temporallog.Logger
	refreshFailed bool
}

func (l *workloadReplayLogger) Warn(msg string, keyvals ...any) {
	if msg == "Slurm workload refresh failed" {
		l.refreshFailed = true
	}
	l.Logger.Warn(msg, keyvals...)
}

func (h *workloadHistory) replay(fn func(workflow.Context) error) *workloadReplayLogger {
	h.t.Helper()
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{
			WorkflowTaskCompletedEventId: h.completed,
		}},
	})
	r, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{EnableLoggingInReplay: true})
	if err != nil {
		h.t.Fatal(err)
	}
	logger := &workloadReplayLogger{Logger: temporallog.NewStructuredLogger(slogt.New(h.t))}
	r.RegisterWorkflowWithOptions(fn, workflow.RegisterOptions{Name: "workload"})
	if err := r.ReplayWorkflowHistory(logger, &h.h); err != nil {
		h.t.Fatal(err)
	}
	return logger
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

func (h *workloadHistory) listNode(node *noderegistry.DatacenterNode) {
	h.activity("noderegistry/list_nodes", noderegistry.ListNodesWithFiltersResult{Nodes: []*noderegistry.DatacenterNode{node}, Total: 1}, nil)
}

func (h *workloadHistory) expireDuringLookup(timer int64) {
	lookup := h.schedule("noderegistry/list_nodes")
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

func (h *workloadHistory) activityTimeout(name string) {
	id := h.schedule(name)
	h.now = h.now.Add(2 * time.Minute)
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_TIMED_OUT,
		Attributes: &historypb.HistoryEvent_ActivityTaskTimedOutEventAttributes{ActivityTaskTimedOutEventAttributes: &historypb.ActivityTaskTimedOutEventAttributes{
			ScheduledEventId: id, RetryState: enumspb.RETRY_STATE_TIMEOUT,
			Failure: temporal.GetDefaultFailureConverter().ErrorToFailure(temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_SCHEDULE_TO_CLOSE, nil)),
		}},
	})
	h.task(0)
}

func (h *workloadHistory) schedule(name string) int64 {
	return h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_ActivityTaskScheduledEventAttributes{ActivityTaskScheduledEventAttributes: &historypb.ActivityTaskScheduledEventAttributes{
			ActivityId: fmt.Sprint(len(h.h.Events) + 1), ActivityType: &commonpb.ActivityType{Name: name}, WorkflowTaskCompletedEventId: h.completed,
			TaskQueue: &taskqueuepb.TaskQueue{Name: "test"}, StartToCloseTimeout: durationpb.New(time.Minute),
		}},
	})
}

func (h *workloadHistory) activity(name string, result any, err error) {
	h.finishActivity(h.schedule(name), result, err, 0)
}

func (h *workloadHistory) delayedSuccess(name string, result any) {
	// The activity finishes inside the two-minute budget. Only the next
	// workflow task is late, before the timer has been delivered.
	id := h.schedule(name)
	h.now = h.now.Add(119 * time.Second)
	h.finishActivity(id, result, nil, 2*time.Second)
}

func (h *workloadHistory) finishActivity(scheduled int64, result any, err error, delay time.Duration) {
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
	h.task(delay)
}
