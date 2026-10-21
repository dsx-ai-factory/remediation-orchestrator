// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package scriptworkflow

import (
	"fmt"
	"io"
	"strings"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalcodec"
)

// isSanityCheckEvent returns whether adding, removing, or reordering the event
// would trigger Temporal's sanity checker.
// https://docs.temporal.io/develop/go/versioning#sanity-checking
func isSanityCheckEvent(event *history.HistoryEvent) bool {
	switch event.EventType {
	case
		// ExecuteActivity
		enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED,
		enums.EVENT_TYPE_ACTIVITY_TASK_STARTED,
		enums.EVENT_TYPE_ACTIVITY_TASK_FAILED,
		enums.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		enums.EVENT_TYPE_ACTIVITY_TASK_CANCELED,
		// NewTimer / Sleep / GetSignalChannel
		enums.EVENT_TYPE_TIMER_STARTED,
		enums.EVENT_TYPE_TIMER_FIRED,
		// SignalExternalWorkflow
		enums.EVENT_TYPE_SIGNAL_EXTERNAL_WORKFLOW_EXECUTION_INITIATED,
		// ExecuteChildWorkflow
		enums.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_INITIATED,
		enums.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_FAILED,
		enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED,
		enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_FAILED,
		enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_TERMINATED,
		// RequestCancelExternalWorkflow
		enums.EVENT_TYPE_REQUEST_CANCEL_EXTERNAL_WORKFLOW_EXECUTION_FAILED,
		enums.EVENT_TYPE_REQUEST_CANCEL_EXTERNAL_WORKFLOW_EXECUTION_INITIATED:
		return true
	case enums.EVENT_TYPE_MARKER_RECORDED:
		// SideEffect
		return event.GetMarkerRecordedEventAttributes().MarkerName == "SideEffect"
	default:
		return false
	}
}

type replayInterceptor struct {
	interceptor.WorkerInterceptorBase
	l           io.Writer
	recorded    bool
	history     *history.History
	idx         int
	activityMap map[int64]string
	// versions holds the pre-scanned version markers from the full history.
	// Used only for the interceptor's own mismatch diagnostics — never returned
	// to the workflow code, so that the SDK resolves GetVersion the same way
	// production would.
	versions map[string]workflow.Version
}

// NewReplayInterceptor preempts the Temporal sanity checker by first checking against the history
// before executing an action and records the first mismatch encountered.
func NewReplayInterceptor(l io.Writer, h *history.History) (*replayInterceptor, error) {
	workerEvents := make([]*history.HistoryEvent, 0)

	for _, e := range h.Events {
		if isSanityCheckEvent(e) {
			workerEvents = append(workerEvents, e)
		}
	}

	w := &replayInterceptor{
		l:           l,
		history:     &history.History{Events: workerEvents},
		activityMap: make(map[int64]string),
		versions:    make(map[string]workflow.Version),
	}

	for _, e := range h.Events {
		if e.EventType == enums.EVENT_TYPE_MARKER_RECORDED && e.GetMarkerRecordedEventAttributes().MarkerName == "Version" {
			for i, changeID := range e.GetMarkerRecordedEventAttributes().GetDetails()["change-id"].GetPayloads() {
				var versionInt int
				if err := temporalcodec.FromPayload(e.GetMarkerRecordedEventAttributes().GetDetails()["version"].GetPayloads()[i], &versionInt); err != nil {
					return nil, fmt.Errorf("failed to decode workflow version: %w", err)
				}

				changeIDStr := ""
				if err := temporalcodec.FromPayload(changeID, &changeIDStr); err != nil {
					return nil, fmt.Errorf("failed to unmarshal change ID: %v", err)
				}

				w.versions[changeIDStr] = workflow.Version(versionInt)
			}
		} else if e.EventType == enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED {
			w.activityMap[e.GetEventId()] = e.GetActivityTaskScheduledEventAttributes().ActivityType.GetName()
		}
	}

	return w, nil
}

func (r *replayInterceptor) InterceptWorkflow(
	ctx workflow.Context,
	next interceptor.WorkflowInboundInterceptor,
) interceptor.WorkflowInboundInterceptor {
	i := &replayInboundInterceptor{root: r}
	i.Next = next
	return i
}

func (r *replayInterceptor) recordMismatch(got string) {
	if r.recorded {
		return
	}

	paddingLength := 11
	padding := strings.Repeat(" ", paddingLength)
	expected := make([]string, 0)

	for _, e := range r.history.Events {
		expected = append(expected, fmt.Sprintf("%s%d. %s: %s", padding, e.GetEventId(), e.EventType, r.getEventName(e)))
	}
	if r.idx < len(expected) {
		expected[r.idx] = "[EXPECTED] " + expected[r.idx][paddingLength:]
	}

	gotEvents := make([]string, r.idx)
	copy(gotEvents, expected[:r.idx])
	eventID := "?"
	if r.idx < len(expected) {
		eventID = fmt.Sprintf("%d", r.history.Events[r.idx].GetEventId())
	}
	gotEvents = append(gotEvents, fmt.Sprintf("[MISMATCH] %s. %s", eventID, got))

	end := r.idx + 5
	if end >= len(expected) {
		end = len(expected) - 1
	}
	start := r.idx - 9
	if start < 0 {
		start = 0
	}
	if 0 <= start && start < len(expected) && 0 <= end && end < len(expected) {
		expected = expected[start:end]
	}

	if len(gotEvents) > 10 {
		gotEvents = gotEvents[len(gotEvents)-10:]
	}

	fmt.Fprintf(r.l, `
Expected:
%s

Got:
%s
`, strings.Join(expected, "\n"), strings.Join(gotEvents, "\n"))

	r.recorded = true
}

func (r *replayInterceptor) getEventName(e *history.HistoryEvent) string {
	switch e.EventType {
	// ExecuteActivity
	case enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED:
		return e.GetActivityTaskScheduledEventAttributes().ActivityType.GetName()
	case enums.EVENT_TYPE_ACTIVITY_TASK_STARTED:
		return r.activityMap[e.GetActivityTaskStartedEventAttributes().ScheduledEventId]
	case enums.EVENT_TYPE_ACTIVITY_TASK_COMPLETED:
		return r.activityMap[e.GetActivityTaskCompletedEventAttributes().ScheduledEventId]
	case enums.EVENT_TYPE_ACTIVITY_TASK_FAILED:
		return r.activityMap[e.GetActivityTaskFailedEventAttributes().ScheduledEventId]
	case enums.EVENT_TYPE_ACTIVITY_TASK_CANCELED:
		return r.activityMap[e.GetActivityTaskCanceledEventAttributes().ScheduledEventId]

	// NewTimer / Sleep / GetSignalChannel
	case enums.EVENT_TYPE_TIMER_STARTED:
		return e.GetTimerStartedEventAttributes().TimerId
	case enums.EVENT_TYPE_TIMER_FIRED:
		return e.GetTimerFiredEventAttributes().TimerId

	// SignalExternalWorkflow
	case enums.EVENT_TYPE_SIGNAL_EXTERNAL_WORKFLOW_EXECUTION_INITIATED:
		return e.GetSignalExternalWorkflowExecutionInitiatedEventAttributes().SignalName

	// SideEffect
	case enums.EVENT_TYPE_MARKER_RECORDED:
		return e.GetMarkerRecordedEventAttributes().MarkerName

	// ExecuteChildWorkflow
	case enums.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_INITIATED:
		return e.GetStartChildWorkflowExecutionInitiatedEventAttributes().WorkflowType.GetName()
	case enums.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_FAILED:
		return e.GetStartChildWorkflowExecutionFailedEventAttributes().WorkflowType.GetName()
	case enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED:
		return e.GetChildWorkflowExecutionCompletedEventAttributes().WorkflowType.GetName()
	case enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_FAILED:
		return e.GetChildWorkflowExecutionFailedEventAttributes().WorkflowType.GetName()
	case enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_TERMINATED:
		return e.GetChildWorkflowExecutionTerminatedEventAttributes().WorkflowType.GetName()

	// RequestCancelExternalWorkflow
	case enums.EVENT_TYPE_REQUEST_CANCEL_EXTERNAL_WORKFLOW_EXECUTION_INITIATED:
		return e.GetRequestCancelExternalWorkflowExecutionInitiatedEventAttributes().WorkflowExecution.GetWorkflowId()
	case enums.EVENT_TYPE_REQUEST_CANCEL_EXTERNAL_WORKFLOW_EXECUTION_FAILED:
		return e.GetRequestCancelExternalWorkflowExecutionFailedEventAttributes().WorkflowExecution.GetWorkflowId()

	default:
		return ""
	}
}

type replayInboundInterceptor struct {
	interceptor.WorkflowInboundInterceptorBase
	root *replayInterceptor
}

func (r *replayInboundInterceptor) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	i := &replayOutboundInterceptor{root: r.root}
	i.Next = outbound
	return r.Next.Init(i)
}

// ExecuteWorkflow implements interceptor.WorkflowInboundInterceptor.ExecuteWorkflow.
func (r *replayInboundInterceptor) ExecuteWorkflow(ctx workflow.Context, in *interceptor.ExecuteWorkflowInput) (interface{}, error) {
	res, err := r.Next.ExecuteWorkflow(ctx, in)
	if r.root.idx < len(r.root.history.Events) {
		// missing event(s)
		r.root.recordMismatch("")
	}
	if err != nil {
		workflow.GetLogger(ctx).Error("failed to execute workflow", "error", err)
	}
	return res, err
}

type replayOutboundInterceptor struct {
	interceptor.WorkflowOutboundInterceptorBase
	root *replayInterceptor
}

// matchEvent checks if one of the potential got types matches the expected event type.
// This kind of check is typically done when we don't yet know the outcome of a workflow
// action (i.e. ActivityTask[Completed|Failed]) but want to prevent the Temporal sanity
// checker from erroring first before resolving the action. This does not increment the
// history index pointer.
func (r *replayOutboundInterceptor) matchEvent(got string, gotTypes ...enums.EventType) *history.HistoryEvent {
	if r.root.idx >= len(r.root.history.Events) {
		r.root.recordMismatch(fmt.Sprintf("%s: %s", gotTypes[0], got))
		return nil
	}

	expected := r.root.history.Events[r.root.idx]

	for _, gotType := range gotTypes {
		if expected.EventType == gotType {
			return expected
		}
	}

	r.root.recordMismatch(fmt.Sprintf("%s: %s", gotTypes[0], got))
	return nil
}

// checkEvent checks that the event type and name match the expected event
// and increments the history index pointer.
func (r *replayOutboundInterceptor) checkEvent(got string, gotType enums.EventType) {
	expected := r.matchEvent(got, gotType)
	if expected == nil {
		return
	}

	expectedName := r.root.getEventName(expected)

	if got != "" && expectedName != got {
		r.root.recordMismatch(fmt.Sprintf("%s: %s", gotType, got))
		return
	}

	r.root.idx += 1
}

// GetVersion delegates to the SDK so replay sees the same GetVersion behavior as
// production. The pre-scanned versions map is retained for the interceptor's own
// diagnostics: when the SDK returns a different value than what the history
// recorded, we log the divergence so the mismatch report can distinguish a
// GetVersion resolution issue from an actual missing/reordered command.
func (r *replayOutboundInterceptor) GetVersion(ctx workflow.Context, changeID string, minSupported workflow.Version, maxSupported workflow.Version) workflow.Version {
	sdkVersion := r.Next.GetVersion(ctx, changeID, minSupported, maxSupported)
	if recorded, ok := r.root.versions[changeID]; ok && sdkVersion != recorded {
		fmt.Fprintf(r.root.l, "GetVersion(%q) divergence: history recorded %d, SDK returned %d (subsequent mismatch may be a side-effect)\n", changeID, recorded, sdkVersion)
	}
	return sdkVersion
}

func (r *replayOutboundInterceptor) AwaitWithTimeout(ctx workflow.Context, timeout time.Duration, condition func() bool) (bool, error) {
	r.checkEvent("", enums.EVENT_TYPE_TIMER_STARTED)

	ok, err := r.WorkflowOutboundInterceptorBase.AwaitWithTimeout(ctx, timeout, condition)
	if !ok {
		r.checkEvent("", enums.EVENT_TYPE_TIMER_FIRED)
	}

	return ok, err
}

// RequestCancelExternalWorkflow implements interceptor.WorkflowOutboundInterceptor.RequestCancelExternalWorkflow.
// We expect this to produce 2 history events:
//  1. RequestCancelExternalWorkflowExecution[Initiated|Failed]
//  2. ExternalWorkflowExecutionCancelRequested (ignored during replay)
func (r *replayOutboundInterceptor) RequestCancelExternalWorkflow(ctx workflow.Context, workflowID string, runID string) workflow.Future {
	expected := r.matchEvent(workflowID,
		enums.EVENT_TYPE_REQUEST_CANCEL_EXTERNAL_WORKFLOW_EXECUTION_INITIATED,
		enums.EVENT_TYPE_REQUEST_CANCEL_EXTERNAL_WORKFLOW_EXECUTION_FAILED,
	)
	if expected != nil {
		// Just use the expected event type since we don't actually execute this and don't know
		// whether it's supposed to succeed or fail besides looking at the history.
		r.checkEvent(workflowID, expected.EventType)
	}

	return r.Next.RequestCancelExternalWorkflow(ctx, workflowID, runID)
}

// childWorkflow implements workflow.ChildWorkflowFuture.
type childWorkflow struct {
	fut               workflow.ChildWorkflowFuture
	childWorkflowType string
	r                 *replayOutboundInterceptor
}

func (cw *childWorkflow) Get(ctx workflow.Context, valuePtr interface{}) error {
	cw.r.matchEvent(cw.childWorkflowType,
		enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED,
		enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_FAILED,
		enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_TERMINATED,
	)

	err := cw.fut.Get(ctx, valuePtr)

	if err != nil {
		expected := cw.r.matchEvent(cw.childWorkflowType,
			enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_FAILED,
			enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_TERMINATED,
		)
		if expected != nil {
			// Just use the expected event type since we don't actually execute this and don't know
			// whether it's supposed to succeed or fail besides looking at the history.
			cw.r.checkEvent(cw.childWorkflowType, expected.EventType)
		}
	} else {
		cw.r.checkEvent(cw.childWorkflowType, enums.EVENT_TYPE_CHILD_WORKFLOW_EXECUTION_COMPLETED)
	}

	return err
}

func (cw *childWorkflow) GetChildWorkflowExecution() workflow.Future {
	return cw.fut.GetChildWorkflowExecution()
}

func (cw *childWorkflow) SignalChildWorkflow(ctx workflow.Context, signalName string, signalInput interface{}) workflow.Future {
	return cw.fut.SignalChildWorkflow(ctx, signalName, signalInput)
}

func (cw *childWorkflow) IsReady() bool {
	return cw.fut.IsReady()
}

// ExecuteChildWorkflow implements interceptor.WorkflowOutboundInterceptor.ExecuteChildWorkflow.
// We expect this to produce 2 history events:
//  1. StartChildWorkflowExecution[Initiated|Failed]
//  2. ChildWorkflowExecutionStarted (ignored during replay)
//  3. ChildWorkflowExecution[Completed|Failed|Terminated]
func (r *replayOutboundInterceptor) ExecuteChildWorkflow(ctx workflow.Context, childWorkflowType string, args ...any) workflow.ChildWorkflowFuture {
	expected := r.matchEvent(childWorkflowType,
		enums.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_INITIATED,
		enums.EVENT_TYPE_START_CHILD_WORKFLOW_EXECUTION_FAILED,
	)
	if expected != nil {
		// Just use the expected event type since we don't actually execute this and don't know
		// whether it's supposed to succeed or fail besides looking at the history.
		r.checkEvent(childWorkflowType, expected.EventType)
	}

	return &childWorkflow{r: r, childWorkflowType: childWorkflowType, fut: r.Next.ExecuteChildWorkflow(ctx, childWorkflowType, args...)}
}

// SideEffect implements interceptor.WorkflowOutboundInterceptor.SideEffect.
// We expect this to produce 1 history event:
//  1. MarkerRecorded
func (r *replayOutboundInterceptor) SideEffect(ctx workflow.Context, f func(ctx workflow.Context) interface{}) converter.EncodedValue {
	r.checkEvent("SideEffect", enums.EVENT_TYPE_MARKER_RECORDED)
	return r.Next.SideEffect(ctx, f)
}

// SignalExternalWorkflow implements interceptor.WorkflowOutboundInterceptor.SignalExternalWorkflow.
// We expect this to produce 2 history events:
//  1. SignalExternalWorkflowExecutionInitiated
//  2. SignalExternalWorkflowExecutionFailed or ExternalWorkflowExecutionSignaled (ignored during replay)
func (r *replayOutboundInterceptor) SignalExternalWorkflow(ctx workflow.Context, workflowID string, runID string, signalName string, signalInput interface{}) workflow.Future {
	r.checkEvent(signalName, enums.EVENT_TYPE_SIGNAL_EXTERNAL_WORKFLOW_EXECUTION_INITIATED)
	return r.Next.SignalExternalWorkflow(ctx, workflowID, runID, signalName, signalInput)
}

// Sleep implements interceptor.WorkflowOutboundInterceptor.Sleep.
// We expect this to produce 2 history events:
//  1. TimerStarted
//  2. TimerFired
func (r *replayOutboundInterceptor) Sleep(ctx workflow.Context, d time.Duration) error {
	return r.NewTimer(ctx, d).Get(ctx, nil)
}

// NewTimer implements interceptor.WorkflowOutboundInterceptor.NewTimer.
// We expect this to produce 2 history events:
//  1. TimerStarted
//  2. TimerFired
func (r *replayOutboundInterceptor) NewTimer(ctx workflow.Context, d time.Duration) workflow.Future {
	r.checkEvent("", enums.EVENT_TYPE_TIMER_STARTED)
	return r.Next.NewTimer(ctx, d)
}

// wrappedActivity implements workflow.Future.
type wrappedActivity struct {
	fut          workflow.Future
	activityType string
	r            *replayOutboundInterceptor
}

func (wa *wrappedActivity) Get(ctx workflow.Context, valuePtr interface{}) error {
	wa.r.matchEvent(wa.activityType,
		enums.EVENT_TYPE_ACTIVITY_TASK_COMPLETED,
		enums.EVENT_TYPE_ACTIVITY_TASK_FAILED,
		enums.EVENT_TYPE_ACTIVITY_TASK_CANCELED,
	)

	err := wa.fut.Get(ctx, valuePtr)

	if err != nil {
		expected := wa.r.matchEvent(wa.activityType,
			enums.EVENT_TYPE_ACTIVITY_TASK_FAILED,
			enums.EVENT_TYPE_ACTIVITY_TASK_CANCELED,
		)
		if expected != nil {
			// Just use the expected event type since we don't actually execute this and don't know
			// whether it's supposed to succeed or fail besides looking at the history.
			wa.r.checkEvent(wa.activityType, expected.EventType)
		}
	} else {
		wa.r.checkEvent(wa.activityType, enums.EVENT_TYPE_ACTIVITY_TASK_COMPLETED)
	}

	return err
}

func (wa *wrappedActivity) IsReady() bool {
	return wa.fut.IsReady()
}

// ExecuteActivity implements interceptor.WorkflowOutboundInterceptor.ExecuteActivity.
// We expect this to produce 3 history events:
//  1. ActivityTaskScheduled
//  2. ActivityTaskStarted
//  3. ActivityTask[Completed|Failed|Canceled]
func (r *replayOutboundInterceptor) ExecuteActivity(ctx workflow.Context, activityType string, args ...interface{}) workflow.Future {
	r.checkEvent(activityType, enums.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED)
	r.checkEvent(activityType, enums.EVENT_TYPE_ACTIVITY_TASK_STARTED)
	fut := r.Next.ExecuteActivity(ctx, activityType, args...)
	return &wrappedActivity{r: r, activityType: activityType, fut: fut}
}

type analysisInterceptor struct {
	interceptor.WorkerInterceptorBase
	log *AnalysisLog
}

// NewAnalysisInterceptor adds activity events to the analysis log.
func NewAnalysisInterceptor(log *AnalysisLog) *analysisInterceptor {
	return &analysisInterceptor{log: log}
}

func (a *analysisInterceptor) InterceptWorkflow(
	ctx workflow.Context,
	next interceptor.WorkflowInboundInterceptor,
) interceptor.WorkflowInboundInterceptor {
	i := &analysisInboundInterceptor{root: a}
	i.Next = next
	return i
}

type analysisInboundInterceptor struct {
	interceptor.WorkflowInboundInterceptorBase
	root *analysisInterceptor
}

func (a *analysisInboundInterceptor) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	i := &analysisOutboundInterceptor{root: a.root}
	i.Next = outbound
	return a.Next.Init(i)
}

type analysisOutboundInterceptor struct {
	interceptor.WorkflowOutboundInterceptorBase
	root               *analysisInterceptor
	currentActivitySeq int
}

// wrappedAnalysisActivity implements workflow.Future.
type wrappedAnalysisActivity struct {
	fut                     workflow.Future
	activityType            string
	activityStartSequenceID int
	a                       *analysisOutboundInterceptor
}

type wrappedAnalysisChildWorkflow struct {
	fut                          workflow.ChildWorkflowFuture
	workflowType                 string
	workflowID                   string
	runID                        string
	childWorkflowStartSequenceID int
	parentActivitySeq            int
	a                            *analysisOutboundInterceptor
	recorded                     bool
}

func (wa *wrappedAnalysisActivity) Get(ctx workflow.Context, valuePtr interface{}) error {
	err := wa.fut.Get(ctx, valuePtr)

	// Get completion timestamp
	timestamp := workflow.Now(ctx)

	if err != nil {
		event := NewActivityFailEvent(wa.activityType, err.Error())
		event.Details.ActivityStartSequenceID = wa.activityStartSequenceID
		event.SetTiming(&TemporalTimingInfo{
			Timestamp: timestamp,
		})
		wa.a.root.log.AppendTypedEvent(event)
	} else {
		var result any
		wa.fut.Get(ctx, &result)
		resultMap, ok := result.(map[string]any)
		if !ok && result != nil {
			resultMap = map[string]any{"result": result}
		}
		event := NewActivityCompleteEvent(wa.activityType, resultMap)
		event.Details.ActivityStartSequenceID = wa.activityStartSequenceID
		event.SetTiming(&TemporalTimingInfo{
			Timestamp: timestamp,
		})
		wa.a.root.log.AppendTypedEvent(event)
	}

	if wa.a.currentActivitySeq == wa.activityStartSequenceID {
		wa.a.currentActivitySeq = 0
	}

	return err
}

func (wa *wrappedAnalysisActivity) IsReady() bool {
	return wa.fut.IsReady()
}

func (a *analysisOutboundInterceptor) ExecuteActivity(ctx workflow.Context, activityType string, args ...interface{}) workflow.Future {
	argsSlice := make([]any, len(args))
	copy(argsSlice, args)

	// Record timestamp
	timestamp := workflow.Now(ctx)

	// Create and append ActivityStart event with timing
	event := NewActivityStartEvent(activityType, argsSlice)
	event.SetTiming(&TemporalTimingInfo{
		Timestamp: timestamp,
	})
	a.root.log.AppendTypedEvent(event)

	// Get the sequence ID from the event we just added
	startSequenceID := event.GetSequenceID()

	// Track the current activity so child workflows can associate to it
	a.currentActivitySeq = startSequenceID

	fut := a.Next.ExecuteActivity(ctx, activityType, args...)
	return &wrappedAnalysisActivity{
		a:                       a,
		activityType:            activityType,
		activityStartSequenceID: startSequenceID,
		fut:                     fut,
	}
}

func (a *analysisOutboundInterceptor) updateChildWorkflowStartEvent(sequenceID int, workflowID, runID string) {
	a.root.log.updateChildWorkflowExecution(sequenceID, workflowID, runID)
}

func (wc *wrappedAnalysisChildWorkflow) captureChildWorkflowExecutionInfo(ctx workflow.Context) {
	if wc.workflowID != "" || wc.runID != "" {
		return
	}

	var childExecution workflow.Execution
	if err := wc.fut.GetChildWorkflowExecution().Get(ctx, &childExecution); err == nil {
		wc.workflowID = childExecution.ID
		wc.runID = childExecution.RunID
		wc.a.updateChildWorkflowStartEvent(
			wc.childWorkflowStartSequenceID,
			wc.workflowID,
			wc.runID,
		)
	}
}

func (wc *wrappedAnalysisChildWorkflow) Get(ctx workflow.Context, valuePtr interface{}) error {
	err := wc.fut.Get(ctx, valuePtr)

	// Capture execution info once it's available
	wc.captureChildWorkflowExecutionInfo(ctx)

	// Guard against duplicate events: Get() may be called by
	// patterns.select()'s selector callback and again by handle.get().
	if wc.recorded {
		return err
	}
	wc.recorded = true

	timestamp := workflow.Now(ctx)

	if err != nil {
		failEvent := NewChildWorkflowFailEvent(
			wc.workflowType,
			wc.workflowID,
			wc.runID,
			err.Error(),
		)
		failEvent.Details.ChildWorkflowStartSequenceID = wc.childWorkflowStartSequenceID
		failEvent.SetTiming(&TemporalTimingInfo{
			Timestamp: timestamp,
		})
		wc.a.root.log.AppendTypedEvent(failEvent)
		return err
	}

	var result any
	wc.fut.Get(ctx, &result)
	resultMap, ok := result.(map[string]any)
	if !ok && result != nil {
		resultMap = map[string]any{"result": result}
	}

	completeEvent := NewChildWorkflowCompleteEvent(
		wc.workflowType,
		wc.workflowID,
		wc.runID,
		resultMap,
	)
	completeEvent.Details.ChildWorkflowStartSequenceID = wc.childWorkflowStartSequenceID
	completeEvent.SetTiming(&TemporalTimingInfo{
		Timestamp: timestamp,
	})
	wc.a.root.log.AppendTypedEvent(completeEvent)

	return nil
}

func (wc *wrappedAnalysisChildWorkflow) GetChildWorkflowExecution() workflow.Future {
	return wc.fut.GetChildWorkflowExecution()
}

func (wc *wrappedAnalysisChildWorkflow) SignalChildWorkflow(ctx workflow.Context, signalName string, data interface{}) workflow.Future {
	return wc.fut.SignalChildWorkflow(ctx, signalName, data)
}

func (wc *wrappedAnalysisChildWorkflow) IsReady() bool {
	return wc.fut.IsReady()
}

// UnwrapFuture exposes the underlying SDK future for use with
// workflow.Selector, which requires internal SDK types that a wrapper cannot
// implement. See patterns.FutureUnwrapper.
func (wc *wrappedAnalysisChildWorkflow) UnwrapFuture() workflow.Future {
	return wc.fut
}

func (a *analysisOutboundInterceptor) ExecuteChildWorkflow(ctx workflow.Context, childWorkflowType string, args ...interface{}) workflow.ChildWorkflowFuture {
	argsSlice := make([]any, len(args))
	copy(argsSlice, args)

	timestamp := workflow.Now(ctx)

	event := NewChildWorkflowStartEvent(childWorkflowType, "", argsSlice)
	event.Details.ParentActivitySequenceID = a.currentActivitySeq
	event.SetTiming(&TemporalTimingInfo{
		Timestamp: timestamp,
	})
	a.root.log.AppendTypedEvent(event)

	startSequenceID := event.GetSequenceID()
	fut := a.Next.ExecuteChildWorkflow(ctx, childWorkflowType, args...)

	return &wrappedAnalysisChildWorkflow{
		fut:                          fut,
		workflowType:                 childWorkflowType,
		childWorkflowStartSequenceID: startSequenceID,
		parentActivitySeq:            a.currentActivitySeq,
		a:                            a,
	}
}
