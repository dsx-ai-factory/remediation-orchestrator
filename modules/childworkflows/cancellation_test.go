// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package childworkflows_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/proto"

	// builtins looks up its optional slurm dependency by name, which fails
	// unless slurm is linked, so the tests link every public module.
	_ "github.com/dsx-ai-factory/remediation-orchestrator/modules/all"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/core"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptworkflow"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/testenv"
)

// Neither workflow handles cancellation, so a cancelled sleep ends it CANCELED.
// The parent never calls handle.get(), which would turn a cancelled child into
// a result value and let the parent complete instead.
const cancellationScript = `
def child():
    '''Wait to be cancelled.'''
    sleep("1h")

def survivor():
    '''Wait for the release signal, then complete.'''
    testsignal.wait("release")

def parent(attached, detached):
    '''Start children, then wait to be cancelled.

    Args:
        attached: list[string], workflow IDs of children to start attached.
        detached: dict[string:string], parent-close policy name by workflow ID of children to start detached. The ABANDON child waits for a release signal.
    '''
    for workflow_id in attached:
        childworkflow.run_workflow("cancellation.star", "child", {}, workflow_id = workflow_id)
    for workflow_id, policy in detached.items():
        name = "survivor" if policy == "ABANDON" else "child"
        childworkflow.run_workflow("cancellation.star", name, {}, workflow_id = workflow_id, detached = True, parent_close_policy = getattr(childworkflow.ParentClosePolicy, policy))
    sleep("1h")

def held_child():
    '''Report reaching held-child, wait to be cancelled, then stay open in hold until released.'''
    testsignal.reach("held-child")
    sleep("1h")

def hold():
    '''Wait for the release-child signal.'''
    testsignal.wait("release-child")

def returning_parent(child_id):
    '''Start an attached held_child, then wait for the return signal and return without waiting for the child.

    Args:
        child_id: string, workflow ID of the child.
    '''
    childworkflow.run_workflow("cancellation.star", "held_child", {}, workflow_id = child_id)
    testsignal.wait("return")

def handling_parent(child_id):
    '''Start an attached held_child, then wait to be cancelled.

    Args:
        child_id: string, workflow ID of the child.
    '''
    childworkflow.run_workflow("cancellation.star", "held_child", {}, workflow_id = child_id)
    sleep("1h")

def hold_parent(child_id):
    '''Wait for the release-parent signal, then start a detached survivor, as new work.

    Args:
        child_id: string, workflow ID of the child.
    '''
    testsignal.wait("release-parent")
    childworkflow.run_workflow("cancellation.star", "survivor", {}, workflow_id = child_id + "-handler", detached = True)

def getting_parent(child_id):
    '''Start an attached held_child, then wait to be cancelled.

    Args:
        child_id: string, workflow ID of the child.
    '''
    childworkflow.run_workflow("cancellation.star", "held_child", {}, workflow_id = child_id)
    sleep("1h")

def get_handler(child_id):
    '''Start a detached survivor and wait for its result.

    Args:
        child_id: string, workflow ID of the child.
    '''
    handle = childworkflow.run_workflow("cancellation.star", "survivor", {}, workflow_id = child_id + "-result", detached = True)
    testsignal.reach("getting")
    handle.get()

register_workflow(child)
register_workflow(survivor)
register_workflow(parent)
register_workflow(held_child, on_cancel = hold)
register_workflow(returning_parent)
register_workflow(handling_parent, on_cancel = hold_parent)
register_workflow(getting_parent, on_cancel = get_handler)
`

// cleanupActivity is the local activity with which a cancelled parent
// requests cancellation of its attached children. History records it as a
// LocalActivity marker, without its input.
const cleanupActivity = "cancelAttachedChildWorkflows"

// remoteCleanupActivity is the remote activity that runs which recorded
// version 1 of the cleanup use instead.
const remoteCleanupActivity = "core/cancel_workflows"

// maxCleanupMarkerBytes bounds a cleanup marker, which holds only the local
// activity's metadata, however many children it cancels.
const maxCleanupMarkerBytes = 1024

// selfCompleteSkipIndexingActivity is the activity a skip-indexing script
// workflow uses to record its completion after its script has returned.
const selfCompleteSkipIndexingActivity = "scriptserver/self_complete_skip_indexing_workflow_run"

// resultQueryActivity is the activity with which get() looks up a completed
// child's result.
const resultQueryActivity = "core/get_workflow_query_result"

// historyServiceIdentity is the identity the pinned Temporal server gives a
// cancellation request it sends for a workflow, including one applying a
// REQUEST_CANCEL parent-close policy.
const historyServiceIdentity = "history-service"

func TestCancelParent(t *testing.T) {
	env := newEnvironment(t, nil, nil)
	children := []struct {
		name string
		// detachedPolicy is the parent-close policy of a detached child, and
		// empty for an attached child.
		detachedPolicy   string
		afterParentClose enums.WorkflowExecutionStatus
		workflowID       string
		runID            string
	}{
		{name: "attached", afterParentClose: enums.WORKFLOW_EXECUTION_STATUS_CANCELED},
		{name: "terminate", detachedPolicy: "TERMINATE", afterParentClose: enums.WORKFLOW_EXECUTION_STATUS_TERMINATED},
		{name: "request-cancel", detachedPolicy: "REQUEST_CANCEL", afterParentClose: enums.WORKFLOW_EXECUTION_STATUS_CANCELED},
		{name: "abandon", detachedPolicy: "ABANDON", afterParentClose: enums.WORKFLOW_EXECUTION_STATUS_RUNNING},
	}
	attached := []string{}
	detached := map[string]string{}
	for i := range children {
		children[i].workflowID = t.Name() + "-" + children[i].name
		if children[i].detachedPolicy == "" {
			attached = append(attached, children[i].workflowID)
		} else {
			detached[children[i].workflowID] = children[i].detachedPolicy
		}
	}
	parentID, parentRunID := startParent(t, env, attached, detached)
	for i := range children {
		children[i].runID = waitForStatus(t, env, children[i].workflowID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	}

	cancelWorkflow(t, env, parentID, parentRunID)

	waitForStatus(t, env, parentID, parentRunID, enums.WORKFLOW_EXECUTION_STATUS_CANCELED)
	// A detached child gets no cancellation request from its parent. The
	// ABANDON child is checked after its siblings, whose outcomes show the
	// server has applied this parent's close policies.
	if got, want := cancelRequests(t, env, parentID, parentRunID), map[string]bool{attached[0]: true}; !maps.Equal(got, want) {
		t.Fatalf("parent requested cancellation of %v, want %v", got, want)
	}
	// Every child but the ABANDON one closes with its terminal status: the
	// attached child CANCELED, the detached ones as their policies say.
	for _, child := range children {
		if child.detachedPolicy != "ABANDON" {
			waitForStatus(t, env, child.workflowID, child.runID, child.afterParentClose)
		}
	}
	for _, child := range children {
		requests := cancelRequested(t, env, child.workflowID, child.runID)
		switch child.detachedPolicy {
		case "":
			// The SDK's request, which names the parent and its initiating
			// event, or the worker cleanup's, which names no parent; never
			// the close policy's, since this child's policy is ABANDON.
			// This child closes on the first request, so the worker's
			// cleanup may find it closed and send nothing; the tests that
			// hold their child open check the worker's own request.
			if len(requests) == 0 {
				t.Fatalf("%s got no cancellation request", child.name)
			}
			for _, r := range requests {
				external := r.GetExternalWorkflowExecution()
				fromSDK := external.GetWorkflowId() == parentID && external.GetRunId() == parentRunID && r.GetExternalInitiatedEventId() > 0
				fromCleanup := external == nil && r.GetExternalInitiatedEventId() == 0 && r.GetIdentity() != historyServiceIdentity
				if !fromSDK && !fromCleanup {
					t.Fatalf("%s got a cancellation request from neither its parent nor its cleanup: %v", child.name, r)
				}
			}
		case "REQUEST_CANCEL":
			// Only the server applying the parent-close policy: it names the
			// parent but no event in the parent's history.
			if len(requests) != 1 {
				t.Fatalf("%s got %d cancellation requests, want 1: %v", child.name, len(requests), requests)
			}
			r := requests[0]
			if r.GetIdentity() != historyServiceIdentity || r.GetExternalInitiatedEventId() != 0 ||
				r.GetExternalWorkflowExecution().GetWorkflowId() != parentID || r.GetExternalWorkflowExecution().GetRunId() != parentRunID {
				t.Fatalf("%s cancellation request = %v, want one from %q naming parent %s/%s and no parent event", child.name, r, historyServiceIdentity, parentID, parentRunID)
			}
		default:
			if len(requests) != 0 {
				t.Fatalf("%s got cancellation requests %v, want none", child.name, requests)
			}
		}
	}
	for _, child := range children {
		if child.detachedPolicy == "ABANDON" {
			waitForStatus(t, env, child.workflowID, child.runID, child.afterParentClose)
			if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), child.workflowID, child.runID, "release", nil); err != nil {
				t.Fatal(err)
			}
			waitForStatus(t, env, child.workflowID, child.runID, enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
		}
	}
}

// TestCancelDuringSkipIndexingFinalizer cancels a parent after its script has
// returned, while it records its completion for a skip-indexing run with a
// local activity. The parent still sends its attached child a cancellation
// request, for the child's first run, after its finalizer and before it
// closes. The worker's client sends that request to the chain that starts
// with the child's first run. The child stays open in its cancellation
// handler, so the request is not lost to the child having closed after the
// SDK's own request.
func TestCancelDuringSkipIndexingFinalizer(t *testing.T) {
	finalizer := holdActivity(selfCompleteSkipIndexingActivity)
	rpcs := &cancelRPCs{}
	reached, reach := reachedNames()
	env := newEnvironment(t, finalizer.hook, reach, rpcs.option())
	childID := t.Name() + "-child"
	parentID, parentRunID := startSkipIndexingScript(t, env, "returning_parent", map[string]any{"child_id": childID})
	awaitReached(t, env, reached, "held-child")
	childRunID := waitForStatus(t, env, childID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), parentID, parentRunID, "return", nil); err != nil {
		t.Fatal(err)
	}
	finalizer.await(t, env)

	cancelWorkflow(t, env, parentID, parentRunID)
	// Let the parent handle the cancellation before its finalizer returns.
	waitForTaskAfter(t, env, parentID, parentRunID, hasType(enums.EVENT_TYPE_WORKFLOW_EXECUTION_CANCEL_REQUESTED))
	close(finalizer.release)

	waitForStatus(t, env, parentID, parentRunID, enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	events := history(t, env, parentID, parentRunID)
	for _, event := range events {
		if event.GetActivityTaskScheduledEventAttributes().GetActivityType().GetName() == selfCompleteSkipIndexingActivity {
			t.Fatalf("history schedules the finalizer as a remote activity: %v", event)
		}
	}
	finalized := slices.IndexFunc(events, func(e *historypb.HistoryEvent) bool { return isLocalActivity(e, selfCompleteSkipIndexingActivity) })
	requireCleanupBeforeClose(t, events, childRunID, finalized, enums.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED)
	rpcs.require(t, childID, childRunID)
	releaseHeldChild(t, env, childID, childRunID)
}

// TestRestartDuringOnCancel sends a restart command while a cancelled parent
// waits in its cancellation handler for a signal that never comes. The
// retirement cancels the handler, which the parent does not wait for, and the
// parent continues as new after its cleanup, which the restart command
// triggers, and in which the worker's client sends its attached child's first
// run a cancellation request. The child stays open in its own cancellation
// handler, so the request is not lost to the child having closed after the
// SDK's own request.
func TestRestartDuringOnCancel(t *testing.T) {
	rpcs := &cancelRPCs{}
	reached, reach := reachedNames()
	env := newEnvironment(t, nil, reach, rpcs.option())
	childID := t.Name() + "-child"
	parentID, parentRunID := startScript(t, env, "handling_parent", map[string]any{"child_id": childID})
	awaitReached(t, env, reached, "held-child")
	childRunID := waitForStatus(t, env, childID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)

	cancelWorkflow(t, env, parentID, parentRunID)
	// The handler now waits for release-parent, which this test never sends;
	// a parent that ignores the command stays in its handler.
	awaitReached(t, env, reached, "release-parent")
	restart(t, env, parentID, parentRunID)

	waitForStatus(t, env, parentID, parentRunID, enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW)
	events := history(t, env, parentID, parentRunID)
	for _, event := range events {
		if a := event.GetStartChildWorkflowExecutionInitiatedEventAttributes(); a.GetWorkflowId() == childID+"-handler" {
			t.Fatalf("cancelled handler started a child, event %d", event.GetEventId())
		}
	}
	requireCleanupBeforeClose(t, events, childRunID, slices.IndexFunc(events, isSignal(scriptworkflow.ScriptWorkflowControlSignalName)), enums.EVENT_TYPE_WORKFLOW_EXECUTION_CONTINUED_AS_NEW)
	rpcs.require(t, childID, childRunID)
	releaseHeldChild(t, env, childID, childRunID)
}

// TestRestartSkipsCancellation restarts a parent that was not cancelled. It
// neither cancels its attached child nor records the cleanup's version.
func TestRestartSkipsCancellation(t *testing.T) {
	env := newEnvironment(t, nil, nil)
	childID := t.Name() + "-child"
	parentID, parentRunID := startParent(t, env, []string{childID}, map[string]string{})
	childRunID := waitForStatus(t, env, childID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)

	restart(t, env, parentID, parentRunID)

	waitForStatus(t, env, parentID, parentRunID, enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW)
	for _, event := range history(t, env, parentID, parentRunID) {
		if a := event.GetActivityTaskScheduledEventAttributes(); a.GetActivityType().GetName() == remoteCleanupActivity || isCleanup(event) {
			t.Fatalf("restarted parent requested cancellation of its children: %v", event)
		}
		if marker := event.GetMarkerRecordedEventAttributes(); marker != nil && strings.Contains(marker.String(), "cancel-attached-children") {
			t.Fatal("restarted parent recorded the cancellation cleanup version")
		}
	}
	if requests := cancelRequested(t, env, childID, childRunID); len(requests) != 0 {
		t.Fatalf("child of restarted parent got cancellation requests %v", requests)
	}
}

// TestOnCancelStartsWorkWithoutRestart cancels a parent whose cancellation
// handler waits for a signal and then starts a detached child. Without a
// restart, the handler still does its work.
func TestOnCancelStartsWorkWithoutRestart(t *testing.T) {
	reached, reach := reachedNames()
	env := newEnvironment(t, nil, reach)
	childID := t.Name() + "-child"
	parentID, parentRunID := startScript(t, env, "handling_parent", map[string]any{"child_id": childID})
	awaitReached(t, env, reached, "held-child")
	childRunID := waitForStatus(t, env, childID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)

	cancelWorkflow(t, env, parentID, parentRunID)
	awaitReached(t, env, reached, "release-parent")
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), parentID, parentRunID, "release-parent", nil); err != nil {
		t.Fatal(err)
	}
	handlerRunID := waitForStatus(t, env, childID+"-handler", "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	waitForStatus(t, env, parentID, parentRunID, enums.WORKFLOW_EXECUTION_STATUS_CANCELED)
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), childID+"-handler", handlerRunID, "release", nil); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, env, childID+"-handler", handlerRunID, enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	releaseHeldChild(t, env, childID, childRunID)
}

// TestRetiredHandlerStartsNoWork restarts a cancelled parent while its
// cancellation handler waits for a signal, and holds the parent in its child
// cleanup, so the old handler could run. The parent runs its cleanup only
// after the restart command, and the worker's client sends its attached
// child's first run a cancellation request. The signal arrives during the
// cleanup, but the retired handler starts no detached child, and the parent
// continues as new. The child stays open in its own cancellation handler, so
// the request is not lost to the child having closed after the SDK's own
// request.
func TestRetiredHandlerStartsNoWork(t *testing.T) {
	cleanup := holdActivity(cleanupActivity)
	rpcs := &cancelRPCs{}
	reached, reach := reachedNames()
	env := newEnvironment(t, cleanup.hook, reach, rpcs.option())
	childID := t.Name() + "-child"
	parentID, parentRunID := startScript(t, env, "handling_parent", map[string]any{"child_id": childID})
	awaitReached(t, env, reached, "held-child")
	childRunID := waitForStatus(t, env, childID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)

	cancelWorkflow(t, env, parentID, parentRunID)
	awaitReached(t, env, reached, "release-parent")
	restart(t, env, parentID, parentRunID)
	// A parent that ignores the command stays in its handler and never runs
	// its cleanup.
	cleanup.await(t, env)
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), parentID, parentRunID, "release-parent", nil); err != nil {
		t.Fatal(err)
	}
	waitForTaskAfter(t, env, parentID, parentRunID, isSignal("release-parent"))
	close(cleanup.release)

	waitForStatus(t, env, parentID, parentRunID, enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW)
	events := history(t, env, parentID, parentRunID)
	for _, event := range events {
		if a := event.GetStartChildWorkflowExecutionInitiatedEventAttributes(); a.GetWorkflowId() == childID+"-handler" {
			t.Fatalf("retired handler started a child, event %d", event.GetEventId())
		}
	}
	requireCleanupBeforeClose(t, events, childRunID, slices.IndexFunc(events, isSignal(scriptworkflow.ScriptWorkflowControlSignalName)), enums.EVENT_TYPE_WORKFLOW_EXECUTION_CONTINUED_AS_NEW)
	rpcs.require(t, childID, childRunID)
	var notFound *serviceerror.NotFound
	if _, err := env.TemporalService.GetClient().DescribeWorkflowExecution(env.Context(), childID+"-handler", ""); !errors.As(err, &notFound) {
		t.Fatalf("describe handler's child: %v, want not found", err)
	}
	releaseHeldChild(t, env, childID, childRunID)
}

// TestRetiredGetLooksUpNoResult restarts a cancelled parent while its
// cancellation handler waits in get() for a detached child, and holds the
// parent in its child cleanup. The child completes during the cleanup, but
// the retired handler's get() looks up no result.
func TestRetiredGetLooksUpNoResult(t *testing.T) {
	cleanup := holdActivity(cleanupActivity)
	reached, reach := reachedNames()
	env := newEnvironment(t, cleanup.hook, reach)
	childID := t.Name() + "-child"
	parentID, parentRunID := startScript(t, env, "getting_parent", map[string]any{"child_id": childID})
	awaitReached(t, env, reached, "held-child")
	childRunID := waitForStatus(t, env, childID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)

	cancelWorkflow(t, env, parentID, parentRunID)
	awaitReached(t, env, reached, "getting")
	resultID := childID + "-result"
	resultRunID := waitForStatus(t, env, resultID, "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
	restart(t, env, parentID, parentRunID)
	cleanup.await(t, env)
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), resultID, resultRunID, "release", nil); err != nil {
		t.Fatal(err)
	}
	// The parent records the completion of exactly this run of the child.
	waitForTaskAfter(t, env, parentID, parentRunID, func(event *historypb.HistoryEvent) bool {
		execution := event.GetChildWorkflowExecutionCompletedEventAttributes().GetWorkflowExecution()
		return execution.GetWorkflowId() == resultID && execution.GetRunId() == resultRunID
	})
	close(cleanup.release)

	waitForStatus(t, env, parentID, parentRunID, enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW)
	for _, event := range history(t, env, parentID, parentRunID) {
		if name := event.GetActivityTaskScheduledEventAttributes().GetActivityType().GetName(); name == resultQueryActivity {
			t.Fatalf("retired handler looked up its child's result, event %d", event.GetEventId())
		}
	}
	releaseHeldChild(t, env, childID, childRunID)
}

// heldActivity holds every attempt of an activity, remote or local, until
// release is closed or the attempt's context ends. entered closes when the
// first attempt starts.
type heldActivity struct {
	name    string
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func holdActivity(name string) *heldActivity {
	return &heldActivity{name: name, entered: make(chan struct{}), release: make(chan struct{})}
}

func (h *heldActivity) hook(ctx context.Context, activity string, _ int32, _ []any) error {
	if activity != h.name {
		return nil
	}
	h.once.Do(func() { close(h.entered) })
	select {
	case <-h.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// await waits until the activity is held.
func (h *heldActivity) await(t *testing.T, env *testenv.Environment) {
	t.Helper()
	select {
	case <-h.entered:
	case <-env.Context().Done():
		t.Fatalf("%s never ran", h.name)
	}
}

// cancelRPC is the target of one workflow cancellation request.
type cancelRPC struct {
	WorkflowID          string
	RunID               string
	FirstExecutionRunID string
}

// cancelRPCs records the target of each workflow cancellation the worker's
// Temporal client sends, before forwarding it unchanged.
type cancelRPCs struct {
	mu      sync.Mutex
	targets []cancelRPC
}

// option returns a client option that installs the recording interceptor.
func (c *cancelRPCs) option() temporaltest.TemporalClientOption {
	return func(o *client.Options) {
		o.Interceptors = append(o.Interceptors, &cancelRPCInterceptor{rpcs: c})
	}
}

// require fails unless the client sent a cancellation for the chain that
// starts with the given run, naming it by that first run and no run ID.
func (c *cancelRPCs) require(t *testing.T, workflowID, firstRunID string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	want := cancelRPC{WorkflowID: workflowID, FirstExecutionRunID: firstRunID}
	if !slices.Contains(c.targets, want) {
		t.Fatalf("the worker's client sent cancellations to %+v, not to %+v", c.targets, want)
	}
}

type cancelRPCInterceptor struct {
	interceptor.ClientInterceptorBase
	rpcs *cancelRPCs
}

func (i *cancelRPCInterceptor) InterceptClient(next interceptor.ClientOutboundInterceptor) interceptor.ClientOutboundInterceptor {
	return &cancelRPCOutbound{ClientOutboundInterceptorBase: interceptor.ClientOutboundInterceptorBase{Next: next}, rpcs: i.rpcs}
}

type cancelRPCOutbound struct {
	interceptor.ClientOutboundInterceptorBase
	rpcs *cancelRPCs
}

func (o *cancelRPCOutbound) CancelWorkflow(ctx context.Context, in *interceptor.ClientCancelWorkflowInput) error {
	o.rpcs.mu.Lock()
	o.rpcs.targets = append(o.rpcs.targets, cancelRPC{WorkflowID: in.WorkflowID, RunID: in.RunID, FirstExecutionRunID: in.FirstExecutionRunID})
	o.rpcs.mu.Unlock()
	return o.Next.CancelWorkflow(ctx, in)
}

// waitForTaskAfter long-polls the run's history, for at most waitTimeout,
// until the run completes a workflow task after the first event that matches
// trigger. A task completed before that event does not count.
func waitForTaskAfter(t *testing.T, env *testenv.Environment, workflowID, runID string, trigger func(*historypb.HistoryEvent) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(env.Context(), waitTimeout)
	defer cancel()
	events := env.TemporalService.GetClient().GetWorkflowHistory(ctx, workflowID, runID, true, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	triggered := false
	for events.HasNext() {
		event, err := events.Next()
		if err != nil {
			t.Fatalf("%s/%s history: %v", workflowID, runID, err)
		}
		if triggered && event.GetEventType() == enums.EVENT_TYPE_WORKFLOW_TASK_COMPLETED {
			return
		}
		triggered = triggered || trigger(event)
	}
	t.Fatalf("%s/%s closed without completing a workflow task after its trigger", workflowID, runID)
}

// hasType returns a match for events of the given type.
func hasType(eventType enums.EventType) func(*historypb.HistoryEvent) bool {
	return func(event *historypb.HistoryEvent) bool { return event.GetEventType() == eventType }
}

// isSignal returns a match for signals of the given name. A run records a
// signal only once no workflow task is in flight, so a task completed after
// it takes the signal.
func isSignal(name string) func(*historypb.HistoryEvent) bool {
	return func(event *historypb.HistoryEvent) bool {
		return event.GetWorkflowExecutionSignaledEventAttributes().GetSignalName() == name
	}
}

// requireCleanupBeforeClose fails unless events, a closed run's history, hold
// exactly one cleanup marker, recorded after the event at index after and
// before the run's last event, of type closeType; and no remote cleanup
// activity. The marker must stay small and must not name childRunID, which
// it would only if history recorded the cleanup's input.
func requireCleanupBeforeClose(t *testing.T, events []*historypb.HistoryEvent, childRunID string, after int, closeType enums.EventType) {
	t.Helper()
	recorded, cleanups := -1, 0
	for i, event := range events {
		if event.GetActivityTaskScheduledEventAttributes().GetActivityType().GetName() == remoteCleanupActivity {
			t.Fatalf("history schedules %s: %v", remoteCleanupActivity, event)
		}
		if !isCleanup(event) {
			continue
		}
		cleanups++
		recorded = i
		marker := event.GetMarkerRecordedEventAttributes()
		if size := proto.Size(marker); size > maxCleanupMarkerBytes || strings.Contains(marker.String(), childRunID) || marker.GetFailure() != nil {
			t.Fatalf("cleanup marker has %d bytes, names the child %v, or failed: %v", size, strings.Contains(marker.String(), childRunID), marker)
		}
	}
	last := len(events) - 1
	if cleanups != 1 || after < 0 || recorded <= after || recorded >= last || events[last].GetEventType() != closeType {
		t.Fatalf("history has %d cleanups, the last recorded at %d, then %s at %d; want one, after %d, then %s: %v",
			cleanups, recorded, events[last].GetEventType(), last, after, closeType, events)
	}
}

// isCleanup reports whether event records the cleanup's local activity.
func isCleanup(event *historypb.HistoryEvent) bool {
	return isLocalActivity(event, cleanupActivity)
}

// isLocalActivity reports whether event records a local activity of the
// named type.
func isLocalActivity(event *historypb.HistoryEvent, activity string) bool {
	marker := event.GetMarkerRecordedEventAttributes()
	if marker.GetMarkerName() != "LocalActivity" {
		return false
	}
	for _, payload := range marker.GetDetails()["data"].GetPayloads() {
		if strings.Contains(string(payload.GetData()), `"`+activity+`"`) {
			return true
		}
	}
	return false
}

// reachedNames returns a hook for newEnvironment, and the channel on which it
// reports each name a script reaches.
func reachedNames() (<-chan string, func(name string)) {
	reached := make(chan string, 16)
	return reached, func(name string) {
		select {
		case reached <- name:
		default:
		}
	}
}

// awaitReached waits until a script reaches the named point.
func awaitReached(t *testing.T, env *testenv.Environment, reached <-chan string, name string) {
	t.Helper()
	for {
		select {
		case got := <-reached:
			if got == name {
				return
			}
		case <-env.Context().Done():
			t.Fatalf("no script reached %s", name)
		}
	}
}

// releaseHeldChild lets a cancelled held_child leave its handler, and waits
// for it to close cancelled.
func releaseHeldChild(t *testing.T, env *testenv.Environment, childID, childRunID string) {
	t.Helper()
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), childID, childRunID, "release-child", nil); err != nil {
		t.Fatal(err)
	}
	waitForStatus(t, env, childID, childRunID, enums.WORKFLOW_EXECUTION_STATUS_CANCELED)
}

// testSignal lets a script wait for a signal. reached, when set, is called
// outside replay with the name a script reaches or starts to wait for.
type testSignal struct {
	reached func(name string)
}

func (testSignal) Doc() string { return "Wait for test signals." }

func (s testSignal) ToStarDict(*scriptrt.Session, *slog.Logger) scriptrt.StarDict {
	reach := func(ctx workflow.Context, name string) {
		if s.reached != nil && !workflow.IsReplaying(ctx) {
			s.reached(name)
		}
	}
	return scriptrt.StarDict{
		"reach": scriptrt.MakeStarFn(
			"Report reaching a point.",
			[]scriptrt.Param{{Name: "name", Doc: "Point name."}},
			[]scriptrt.Return{},
			func(ctx workflow.Context, name string) error {
				reach(ctx, name)
				return nil
			},
		),
		"wait": scriptrt.MakeStarFn(
			"Wait for a signal.",
			[]scriptrt.Param{{Name: "name", Doc: "Signal name."}},
			[]scriptrt.Return{},
			func(ctx workflow.Context, name string) error {
				reach(ctx, name)
				workflow.GetSignalChannel(ctx, name).Receive(ctx, nil)
				return nil
			},
		),
	}
}

// newEnvironment returns a test environment whose worker activities use a
// Temporal client with clientOptions applied.
func newEnvironment(t *testing.T, hook testenv.ActivityHook, reached func(name string), clientOptions ...temporaltest.TemporalClientOption) *testenv.Environment {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	env, err := testenv.New(ctx, slogt.New(t), testenv.Config{
		TestName:          t.Name(),
		MockDB:            true,
		Scripts:           map[string]string{"cancellation.star": cancellationScript},
		AdditionalModules: []scriptrt.ModuleOptions{scriptrt.WithModule("testsignal", testSignal{reached: reached})},
		ActivityHook:      hook,
		ClientOptions:     clientOptions,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := env.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return env
}

// startParent starts the parent workflow and returns its ID and run ID once
// it is running.
func startParent(t *testing.T, env *testenv.Environment, attached []string, detached map[string]string) (string, string) {
	t.Helper()
	return startScript(t, env, "parent", map[string]any{
		"attached": attached,
		"detached": detached,
	})
}

// startScript starts a workflow of the test script through the script API and
// returns its ID and run ID once it is running.
func startScript(t *testing.T, env *testenv.Environment, name string, args map[string]any) (string, string) {
	t.Helper()
	run, err := env.StartWorkflow("cancellation.star", name, args, nil)
	if err != nil {
		t.Fatal(err)
	}
	return run.GetID(), waitForStatus(t, env, run.GetID(), "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
}

// startSkipIndexingScript starts a skip-indexing script workflow of the test
// script, as a schedule does, and returns its ID and run ID once it is
// running.
func startSkipIndexingScript(t *testing.T, env *testenv.Environment, name string, args map[string]any) (string, string) {
	t.Helper()
	run, err := env.Maestro.ExecuteWorkflow(env.Context(), core.WorkflowExecutionRequest{
		TaskQueue:    env.TemporalWorker.TaskQueue(),
		ScriptName:   "cancellation.star",
		WorkflowName: name,
		Args:         args,
		Options:      []core.ExecuteWorkflowOption{core.WithSkipIndexing(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	return run.GetID(), waitForStatus(t, env, run.GetID(), "", enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
}

// restart sends the restart-with-latest command to a script workflow run.
func restart(t *testing.T, env *testenv.Environment, workflowID, runID string) {
	t.Helper()
	command := scriptworkflow.MakeScriptWorkflowControlCommand(scriptworkflow.ScriptWorkflowControlCommandRestartWithLatest, url.Values{"reason": {"test"}})
	if err := env.TemporalService.GetClient().SignalWorkflow(env.Context(), workflowID, runID, scriptworkflow.ScriptWorkflowControlSignalName, command); err != nil {
		t.Fatal(err)
	}
}

func history(t *testing.T, env *testenv.Environment, workflowID, runID string) []*historypb.HistoryEvent {
	t.Helper()
	var history []*historypb.HistoryEvent
	events := env.TemporalService.GetClient().GetWorkflowHistory(env.Context(), workflowID, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for events.HasNext() {
		event, err := events.Next()
		if err != nil {
			t.Fatal(err)
		}
		history = append(history, event)
	}
	return history
}

// cancelRequests returns the IDs of the workflows the run asked to cancel.
func cancelRequests(t *testing.T, env *testenv.Environment, workflowID, runID string) map[string]bool {
	t.Helper()
	ids := map[string]bool{}
	for _, event := range history(t, env, workflowID, runID) {
		if request := event.GetRequestCancelExternalWorkflowExecutionInitiatedEventAttributes(); request != nil {
			ids[request.GetWorkflowExecution().GetWorkflowId()] = true
		}
	}
	return ids
}

// cancelRequested returns the cancellation requests the run received.
func cancelRequested(t *testing.T, env *testenv.Environment, workflowID, runID string) []*historypb.WorkflowExecutionCancelRequestedEventAttributes {
	t.Helper()
	var requests []*historypb.WorkflowExecutionCancelRequestedEventAttributes
	for _, event := range history(t, env, workflowID, runID) {
		if request := event.GetWorkflowExecutionCancelRequestedEventAttributes(); request != nil {
			requests = append(requests, request)
		}
	}
	return requests
}

// cancelWorkflow cancels a run through the script API, as a user does.
func cancelWorkflow(t *testing.T, env *testenv.Environment, workflowID, runID string) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for name, value := range map[string]string{"workflow_id": workflowID, "run_id": runID} {
		if err := form.WriteField(name, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(env.Context(), http.MethodPost, env.ServerURL+"/api/v1/workflow/cancel", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := env.HTTPClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		resBody, _ := io.ReadAll(res.Body)
		t.Fatalf("cancel %s/%s: status %d: %s", workflowID, runID, res.StatusCode, resBody)
	}
}

// waitTimeout bounds each wait for a run's state, within the environment's
// own deadline.
const waitTimeout = 30 * time.Second

// closeStatuses maps each close event to the status of the run it closes.
var closeStatuses = map[enums.EventType]enums.WorkflowExecutionStatus{
	enums.EVENT_TYPE_WORKFLOW_EXECUTION_COMPLETED:        enums.WORKFLOW_EXECUTION_STATUS_COMPLETED,
	enums.EVENT_TYPE_WORKFLOW_EXECUTION_FAILED:           enums.WORKFLOW_EXECUTION_STATUS_FAILED,
	enums.EVENT_TYPE_WORKFLOW_EXECUTION_TIMED_OUT:        enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT,
	enums.EVENT_TYPE_WORKFLOW_EXECUTION_CANCELED:         enums.WORKFLOW_EXECUTION_STATUS_CANCELED,
	enums.EVENT_TYPE_WORKFLOW_EXECUTION_TERMINATED:       enums.WORKFLOW_EXECUTION_STATUS_TERMINATED,
	enums.EVENT_TYPE_WORKFLOW_EXECUTION_CONTINUED_AS_NEW: enums.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW,
}

// waitForStatus waits, for at most waitTimeout, until the run has the wanted
// status and returns its run ID. A known run that should close is long-polled
// for its close event; any other close fails with the status it closed with.
// Otherwise Temporal is polled: an empty runID means the latest run, which may
// not have started yet, and a closed run never changes status, so any other
// closed status fails at once.
func waitForStatus(t *testing.T, env *testenv.Environment, workflowID, runID string, want enums.WorkflowExecutionStatus) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(env.Context(), waitTimeout)
	defer cancel()
	if runID != "" && want != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
		waitForClose(ctx, t, env, workflowID, runID, want)
		return runID
	}
	var got enums.WorkflowExecutionStatus
	for {
		description, err := env.TemporalService.GetClient().DescribeWorkflowExecution(ctx, workflowID, runID)
		var notFound *serviceerror.NotFound
		switch {
		case err == nil:
			info := description.GetWorkflowExecutionInfo()
			got = info.GetStatus()
			if got == want {
				return info.GetExecution().GetRunId()
			}
			if got != enums.WORKFLOW_EXECUTION_STATUS_RUNNING {
				t.Fatalf("%s/%s status = %s, want %s", workflowID, runID, got, want)
			}
		case !errors.As(err, &notFound) && ctx.Err() == nil:
			t.Fatalf("describe %s/%s: %v", workflowID, runID, err)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s/%s status = %s, want %s: %v", workflowID, runID, got, want, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// waitForClose long-polls the run's history for its close event until ctx
// ends, and fails unless the run closed with the wanted status.
func waitForClose(ctx context.Context, t *testing.T, env *testenv.Environment, workflowID, runID string, want enums.WorkflowExecutionStatus) {
	t.Helper()
	events := env.TemporalService.GetClient().GetWorkflowHistory(ctx, workflowID, runID, true, enums.HISTORY_EVENT_FILTER_TYPE_CLOSE_EVENT)
	for events.HasNext() {
		event, err := events.Next()
		if err != nil {
			t.Fatalf("%s/%s did not close %s: %v", workflowID, runID, want, err)
		}
		got, closed := closeStatuses[event.GetEventType()]
		if !closed {
			continue
		}
		if got != want {
			t.Fatalf("%s/%s closed %s with event %d, want %s", workflowID, runID, got, event.GetEventId(), want)
		}
		return
	}
	t.Fatalf("%s/%s history ended without a close event, want %s", workflowID, runID, want)
}
