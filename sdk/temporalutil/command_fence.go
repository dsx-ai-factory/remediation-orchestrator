// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporalutil

import (
	"slices"

	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"
)

const (
	commandFenceKey          = "workflow-command-fence"
	commandFenceInstalledKey = "workflow-command-fence-installed"
	trustedCleanupKey        = "workflow-trusted-cleanup"
)

// WithCommandFence returns a context in which, on a worker that installed
// CommandFenceInterceptor for the workflow, every command that starts work
// outside the workflow is refused while fence returns an error: activities,
// local activities, child workflows, signals and cancellation requests to
// other workflows. Contexts derived from it, including disconnected ones,
// keep the fence, so it also stops a native call that was already in flight
// when the fence began to refuse, such as one that waited on a feature flag
// and then signals a rate limiter. fence must not yield.
func WithCommandFence(ctx workflow.Context, fence func() error) workflow.Context {
	return workflow.WithValue(ctx, commandFenceKey, fence)
}

// CommandFenceInstalled reports whether the worker running the workflow of
// ctx enforces its command fence, because it installed
// CommandFenceInterceptor for the workflow's type. A workflow that changes
// its commands depending on the fence decides so with a version recorded only
// when this is true, so that a worker without the interceptor, which cannot
// enforce the fence, neither records nor applies it.
func CommandFenceInstalled(ctx workflow.Context) bool {
	installed, _ := ctx.Value(commandFenceInstalledKey).(bool)
	return installed
}

// WithTrustedCleanup returns a context whose commands the fence lets through:
// cleanup that reverts or releases what the run already did, such as
// cancelling its attached children, removing its durable waiters, or
// stopping a remote process that an operation started. Only that cleanup
// sets it, on a context it derives for its own commands; a script, and the
// command that starts an operation's work, never run in such a context.
func WithTrustedCleanup(ctx workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, trustedCleanupKey, true)
}

// CheckCommand returns the error of the fence of ctx, if it has one that
// refuses, and nil otherwise. CommandFenceInterceptor checks it immediately
// before each command; a caller that would record history for a command, such
// as a request ID, or that would start work it must then clean up, may check
// it before doing so. Only trusted cleanup (see WithTrustedCleanup) is not
// fenced.
func CheckCommand(ctx workflow.Context) error {
	fence, ok := ctx.Value(commandFenceKey).(func() error)
	if !ok {
		return nil
	}
	err := fence()
	if err == nil {
		return nil
	}
	if trusted, _ := ctx.Value(trustedCleanupKey).(bool); trusted {
		return nil
	}
	return err
}

// CommandFenceInterceptor returns a worker interceptor that enforces
// WithCommandFence for the given workflow types, and only those. Every worker
// and replayer that runs one of them, live or in replay, must install it to
// replay a history recorded with it, in which the fence may have refused a
// command. A worker or replayer without it neither applies nor records the
// fence (see CommandFenceInstalled), so it runs and replays exactly as before
// the fence existed. It must come last among a worker's interceptors: the SDK
// wraps each interceptor's outbound calls around those of the interceptors
// before it, so the last one sees each command first, and a command it
// refuses reaches no other interceptor, such as one that records or checks
// commands.
func CommandFenceInterceptor(workflowTypes ...string) interceptor.WorkerInterceptor {
	return &commandFenceInterceptor{workflowTypes: workflowTypes}
}

type commandFenceInterceptor struct {
	interceptor.WorkerInterceptorBase
	workflowTypes []string
}

func (i *commandFenceInterceptor) InterceptWorkflow(ctx workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	if !slices.Contains(i.workflowTypes, workflow.GetInfo(ctx).WorkflowType.Name) {
		return next
	}
	return &commandFenceInbound{WorkflowInboundInterceptorBase: interceptor.WorkflowInboundInterceptorBase{Next: next}}
}

type commandFenceInbound struct {
	interceptor.WorkflowInboundInterceptorBase
}

func (i *commandFenceInbound) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	return i.Next.Init(&commandFenceOutbound{WorkflowOutboundInterceptorBase: interceptor.WorkflowOutboundInterceptorBase{Next: outbound}})
}

func (i *commandFenceInbound) ExecuteWorkflow(ctx workflow.Context, in *interceptor.ExecuteWorkflowInput) (any, error) {
	return i.Next.ExecuteWorkflow(workflow.WithValue(ctx, commandFenceInstalledKey, true), in)
}

type commandFenceOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
}

func (o *commandFenceOutbound) ExecuteActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	if err := CheckCommand(ctx); err != nil {
		return refusedFuture(ctx, err)
	}
	return o.Next.ExecuteActivity(ctx, activityType, args...)
}

func (o *commandFenceOutbound) ExecuteLocalActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	if err := CheckCommand(ctx); err != nil {
		return refusedFuture(ctx, err)
	}
	return o.Next.ExecuteLocalActivity(ctx, activityType, args...)
}

func (o *commandFenceOutbound) ExecuteChildWorkflow(ctx workflow.Context, childWorkflowType string, args ...any) workflow.ChildWorkflowFuture {
	if err := CheckCommand(ctx); err != nil {
		return refusedChildWorkflowFuture{refusedFuture(ctx, err)}
	}
	return o.Next.ExecuteChildWorkflow(ctx, childWorkflowType, args...)
}

func (o *commandFenceOutbound) SignalExternalWorkflow(ctx workflow.Context, workflowID, runID, signalName string, arg any) workflow.Future {
	if err := CheckCommand(ctx); err != nil {
		return refusedFuture(ctx, err)
	}
	return o.Next.SignalExternalWorkflow(ctx, workflowID, runID, signalName, arg)
}

func (o *commandFenceOutbound) SignalChildWorkflow(ctx workflow.Context, workflowID, signalName string, arg any) workflow.Future {
	if err := CheckCommand(ctx); err != nil {
		return refusedFuture(ctx, err)
	}
	return o.Next.SignalChildWorkflow(ctx, workflowID, signalName, arg)
}

func (o *commandFenceOutbound) RequestCancelExternalWorkflow(ctx workflow.Context, workflowID, runID string) workflow.Future {
	if err := CheckCommand(ctx); err != nil {
		return refusedFuture(ctx, err)
	}
	return o.Next.RequestCancelExternalWorkflow(ctx, workflowID, runID)
}

// refusedFuture returns a future that has already failed with err, which
// issues no command.
func refusedFuture(ctx workflow.Context, err error) workflow.Future {
	future, settable := workflow.NewFuture(ctx)
	settable.SetError(err)
	return future
}

// refusedChildWorkflowFuture is a child workflow that was never started: its
// result, its execution and every signal to it fail with the refusal.
type refusedChildWorkflowFuture struct {
	workflow.Future
}

func (f refusedChildWorkflowFuture) GetChildWorkflowExecution() workflow.Future { return f.Future }

func (f refusedChildWorkflowFuture) SignalChildWorkflow(workflow.Context, string, any) workflow.Future {
	return f.Future
}
