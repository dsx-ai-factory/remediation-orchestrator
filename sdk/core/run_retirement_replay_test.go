// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"context"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

const (
	retireReplayWorkflowName = "retire-replay-test"
	retireReplayActivity     = "retire_replay/act"
	// retireReplayTimeout bounds each recorded run and the read of its
	// history on the real server.
	retireReplayTimeout = 30 * time.Second
)

// retireReplayWorkflow schedules an activity, retires, then, from a context
// the retirement does not cancel, schedules the same activity through the
// SDK directly, and starts a timer after it. The timer's event follows the
// refused activity in a fenced history, so a replayer that schedules the
// activity instead finds its command does not match the history. It returns
// the second activity's error, if any.
func retireReplayWorkflow(ctx workflow.Context) (string, error) {
	ctx = workflow.WithActivityOptions(WithRunRetirement(ctx), workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
	if err := workflow.ExecuteActivity(ctx, retireReplayActivity).Get(ctx, nil); err != nil {
		return "", err
	}
	Retire(ctx)
	detached, _ := workflow.NewDisconnectedContext(ctx)
	rawErr := workflow.ExecuteActivity(detached, retireReplayActivity).Get(detached, nil)
	if err := workflow.Sleep(ctx, time.Millisecond); err != nil {
		return "", err
	}
	if rawErr != nil {
		return rawErr.Error(), nil
	}
	return "", nil
}

// activityCounter counts the activities that reach it, as a replayer's
// history check or a worker's telemetry interceptor sees them.
type activityCounter struct {
	interceptor.WorkerInterceptorBase
	activities int
}

func (c *activityCounter) InterceptWorkflow(_ workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	return &activityCounterInbound{WorkflowInboundInterceptorBase: interceptor.WorkflowInboundInterceptorBase{Next: next}, counter: c}
}

type activityCounterInbound struct {
	interceptor.WorkflowInboundInterceptorBase
	counter *activityCounter
}

func (i *activityCounterInbound) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	return i.Next.Init(&activityCounterOutbound{WorkflowOutboundInterceptorBase: interceptor.WorkflowOutboundInterceptorBase{Next: outbound}, counter: i.counter})
}

type activityCounterOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
	counter *activityCounter
}

func (o *activityCounterOutbound) ExecuteActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	o.counter.activities++
	return o.Next.ExecuteActivity(ctx, activityType, args...)
}

func replayRetireHistory(history *historypb.History, interceptors ...interceptor.WorkerInterceptor) error {
	replayer, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{Interceptors: interceptors})
	if err != nil {
		return err
	}
	replayer.RegisterWorkflowWithOptions(retireReplayWorkflow, workflow.RegisterOptions{Name: retireReplayWorkflowName})
	return replayer.ReplayWorkflowHistory(nil, history)
}

// recordRun starts w, runs workflowName on queue, with the queue as its
// workflow ID, decodes its result into result, and returns the run's full
// history in order, all within retireReplayTimeout.
func recordRun(t *testing.T, tc client.Client, w worker.Worker, queue, workflowName string, result any) *historypb.History {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), retireReplayTimeout)
	defer cancel()
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	run, err := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: queue, TaskQueue: queue, WorkflowExecutionTimeout: retireReplayTimeout}, workflowName)
	if err != nil {
		t.Fatal(err)
	}
	if err := run.Get(ctx, result); err != nil {
		t.Fatal(err)
	}

	history := &historypb.History{}
	iter := tc.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	for iter.HasNext() {
		event, err := iter.Next()
		if err != nil {
			t.Fatal(err)
		}
		history.Events = append(history.Events, event)
	}
	return history
}

// TestRetiredRunReplaysAcrossFenceEras records, on a real server, a run that
// retires and then schedules an activity through the SDK directly: once on a
// worker that installs the command fence last among its interceptors, which
// refuses the activity, and once on a worker without it, as before the fence,
// which schedules it. Each history replays on a replayer that installs the
// fence last, as scriptworkflow's replayers do, and an interceptor before the
// fence sees only the activities the history scheduled. A fenced history does
// not replay without the fence, which is why every replayer installs it.
func TestRetiredRunReplaysAcrossFenceEras(t *testing.T) {
	tc := temporaltest.GetSharedTemporal(t).GetClient()
	for _, era := range []struct {
		name      string
		queue     string
		fenced    bool
		scheduled int
		refusal   string
	}{
		{"fenced", "retire-replay-fenced", true, 1, ErrRunRetired.Error()},
		{"before the fence", "retire-replay-legacy", false, 2, ""},
	} {
		t.Run(era.name, func(t *testing.T) {
			var interceptors []interceptor.WorkerInterceptor
			if era.fenced {
				interceptors = append(interceptors, temporalutil.CommandFenceInterceptor(retireReplayWorkflowName))
			}
			w := worker.New(tc, era.queue, worker.Options{Interceptors: interceptors})
			w.RegisterWorkflowWithOptions(retireReplayWorkflow, workflow.RegisterOptions{Name: retireReplayWorkflowName})
			w.RegisterActivityWithOptions(func(context.Context) error { return nil }, activity.RegisterOptions{Name: retireReplayActivity})
			var refusal string
			history := recordRun(t, tc, w, era.queue, retireReplayWorkflowName, &refusal)
			if refusal != era.refusal {
				t.Fatalf("the retired run's activity returned %q, want %q", refusal, era.refusal)
			}
			scheduled := 0
			for _, event := range history.GetEvents() {
				if event.GetEventType() == enumspb.EVENT_TYPE_ACTIVITY_TASK_SCHEDULED {
					scheduled++
				}
			}
			if scheduled != era.scheduled {
				t.Fatalf("the history schedules %d activities, want %d", scheduled, era.scheduled)
			}

			counter := &activityCounter{}
			if err := replayRetireHistory(history, counter, temporalutil.CommandFenceInterceptor(retireReplayWorkflowName)); err != nil {
				t.Fatalf("replay with the fence: %v", err)
			}
			if counter.activities != era.scheduled {
				t.Fatalf("%d activities reached the interceptor before the fence in replay, want %d", counter.activities, era.scheduled)
			}
			if era.fenced {
				if err := replayRetireHistory(history); err == nil {
					t.Fatal("a fenced history replayed without the fence interceptor")
				}
			}
		})
	}
}
