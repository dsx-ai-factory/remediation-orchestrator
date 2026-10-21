// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ratelimiter

import (
	"strconv"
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
)

func TestPermissionReplaysCallbackHistories(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		name := "legacy"
		if scoped {
			name = "request scoped"
		}
		t.Run(name, func(t *testing.T) {
			for _, required := range []bool{false, true} {
				replayer := worker.NewWorkflowReplayer()
				replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
					opts := WaitForPermissionOptions{Identifier: "test", WorkflowID: "limiter"}
					if required {
						return RequirePermission(ctx, opts)
					}
					WaitForPermission(ctx, opts)
					return nil
				}, workflow.RegisterOptions{Name: "permission-caller"})
				if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), permissionCallerHistory(t, scoped)); err != nil {
					t.Fatalf("replay required=%t: %v", required, err)
				}
			}
		})
	}
}

func TestRateLimiterReplaysQueuedCallbackHistories(t *testing.T) {
	for _, callback := range []string{"", "permission/scoped"} {
		t.Run("callback="+callback, func(t *testing.T) {
			h := &permissionReplayHistory{t: t}
			h.start("limiter", rateLimiterWorkflowArgs{InProgressRequests: []rateLimitRequest{
				{CallbackWorkflowID: "caller", CallbackRunID: "run", RequestID: "request", CallbackSignalName: callback},
			}})
			completed := h.task()
			signalName := callback
			if signalName == "" {
				signalName = callPermittedSignalName
			}
			h.externalSignal(completed, "caller", "run", signalName, "request")
			h.add(&historypb.HistoryEvent{
				EventType:  enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_CANCEL_REQUESTED,
				Attributes: &historypb.HistoryEvent_WorkflowExecutionCancelRequestedEventAttributes{WorkflowExecutionCancelRequestedEventAttributes: &historypb.WorkflowExecutionCancelRequestedEventAttributes{}},
			})
			completed = h.task()
			h.add(&historypb.HistoryEvent{
				EventType:  enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_CANCELED,
				Attributes: &historypb.HistoryEvent_WorkflowExecutionCanceledEventAttributes{WorkflowExecutionCanceledEventAttributes: &historypb.WorkflowExecutionCanceledEventAttributes{WorkflowTaskCompletedEventId: completed}},
			})
			replayer := worker.NewWorkflowReplayer()
			replayer.RegisterWorkflowWithOptions(RateLimiterWorkflow, workflow.RegisterOptions{Name: "limiter"})
			if err := replayer.ReplayWorkflowHistory(temporallog.NewStructuredLogger(slogt.New(t)), &historypb.History{Events: h.events}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// These histories exercise the callback protocol independently of unrelated tenant commands.
func permissionCallerHistory(t *testing.T, scoped bool) *historypb.History {
	t.Helper()
	h := &permissionReplayHistory{t: t}
	h.start("permission-caller")
	completed := h.task()
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
		Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
			MarkerName: "SideEffect", WorkflowTaskCompletedEventId: completed,
			Details: map[string]*commonpb.Payloads{"side-effect-id": h.payloads(int64(1)), "data": h.payloads("request")},
		}},
	})
	callback := ""
	signalName := callPermittedSignalName
	if scoped {
		callback = callPermittedSignalName + "/request"
		signalName = callback
		h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_MARKER_RECORDED,
			Attributes: &historypb.HistoryEvent_MarkerRecordedEventAttributes{MarkerRecordedEventAttributes: &historypb.MarkerRecordedEventAttributes{
				MarkerName: "Version", WorkflowTaskCompletedEventId: completed,
				Details: map[string]*commonpb.Payloads{"change-id": h.payloads(requestScopedPermissionVersion), "version": h.payloads(workflow.Version(1))},
			}},
		})
		h.add(&historypb.HistoryEvent{
			EventType: enumspb.EVENT_TYPE_UPSERT_WORKFLOW_SEARCH_ATTRIBUTES,
			Attributes: &historypb.HistoryEvent_UpsertWorkflowSearchAttributesEventAttributes{UpsertWorkflowSearchAttributesEventAttributes: &historypb.UpsertWorkflowSearchAttributesEventAttributes{
				WorkflowTaskCompletedEventId: completed,
				SearchAttributes: &commonpb.SearchAttributes{IndexedFields: map[string]*commonpb.Payload{
					"TemporalChangeVersion": h.payloads([]string{requestScopedPermissionVersion + "-1"}).Payloads[0],
				}},
			}},
		})
	}
	h.externalSignal(completed, "limiter", "", waitForRateLimitSignalName, waitForRateLimitSignal{
		CallbackWorkflowID: "caller", CallbackRunID: "run", RequestID: "request", CallbackSignalName: callback,
	})
	completed = h.task()
	timerID := strconv.Itoa(len(h.events) + 1)
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_TIMER_STARTED,
		Attributes: &historypb.HistoryEvent_TimerStartedEventAttributes{TimerStartedEventAttributes: &historypb.TimerStartedEventAttributes{
			TimerId: timerID, StartToFireTimeout: durationpb.New(10 * time.Minute), WorkflowTaskCompletedEventId: completed,
		}},
	})
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionSignaledEventAttributes{WorkflowExecutionSignaledEventAttributes: &historypb.WorkflowExecutionSignaledEventAttributes{
			SignalName: signalName, Input: h.payloads("request"),
		}},
	})
	completed = h.task()
	h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionCompletedEventAttributes{WorkflowExecutionCompletedEventAttributes: &historypb.WorkflowExecutionCompletedEventAttributes{WorkflowTaskCompletedEventId: completed}},
	})
	return &historypb.History{Events: h.events}
}

type permissionReplayHistory struct {
	t      *testing.T
	events []*historypb.HistoryEvent
}

func (h *permissionReplayHistory) payloads(values ...any) *commonpb.Payloads {
	h.t.Helper()
	p, err := converter.GetDefaultDataConverter().ToPayloads(values...)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *permissionReplayHistory) add(event *historypb.HistoryEvent) int64 {
	event.EventId = int64(len(h.events) + 1)
	h.events = append(h.events, event)
	return event.EventId
}

func (h *permissionReplayHistory) start(name string, args ...any) {
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_STARTED,
		Attributes: &historypb.HistoryEvent_WorkflowExecutionStartedEventAttributes{WorkflowExecutionStartedEventAttributes: &historypb.WorkflowExecutionStartedEventAttributes{
			WorkflowType: &commonpb.WorkflowType{Name: name}, TaskQueue: &taskqueuepb.TaskQueue{Name: "permission-replay"}, Input: h.payloads(args...),
		}},
	})
}

func (h *permissionReplayHistory) task() int64 {
	scheduled := h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_SCHEDULED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskScheduledEventAttributes{WorkflowTaskScheduledEventAttributes: &historypb.WorkflowTaskScheduledEventAttributes{}},
	})
	started := h.add(&historypb.HistoryEvent{EventType: enumspb.EVENT_TYPE_WORKFLOW_TASK_STARTED})
	return h.add(&historypb.HistoryEvent{
		EventType:  enumspb.EVENT_TYPE_WORKFLOW_TASK_COMPLETED,
		Attributes: &historypb.HistoryEvent_WorkflowTaskCompletedEventAttributes{WorkflowTaskCompletedEventAttributes: &historypb.WorkflowTaskCompletedEventAttributes{ScheduledEventId: scheduled, StartedEventId: started}},
	})
}

func (h *permissionReplayHistory) externalSignal(completed int64, workflowID, runID, name string, arg any) {
	execution := &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: runID}
	initiated := h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_SIGNAL_EXTERNAL_WORKFLOW_EXECUTION_INITIATED,
		Attributes: &historypb.HistoryEvent_SignalExternalWorkflowExecutionInitiatedEventAttributes{SignalExternalWorkflowExecutionInitiatedEventAttributes: &historypb.SignalExternalWorkflowExecutionInitiatedEventAttributes{
			WorkflowTaskCompletedEventId: completed, Namespace: "ReplayNamespace", WorkflowExecution: execution,
			SignalName: name, Input: h.payloads(arg), Control: strconv.Itoa(len(h.events) + 1),
		}},
	})
	h.add(&historypb.HistoryEvent{
		EventType: enumspb.EVENT_TYPE_EXTERNAL_WORKFLOW_EXECUTION_SIGNALED,
		Attributes: &historypb.HistoryEvent_ExternalWorkflowExecutionSignaledEventAttributes{ExternalWorkflowExecutionSignaledEventAttributes: &historypb.ExternalWorkflowExecutionSignaledEventAttributes{
			InitiatedEventId: initiated, Namespace: "ReplayNamespace", WorkflowExecution: execution,
		}},
	})
}
