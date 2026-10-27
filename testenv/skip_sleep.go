// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"time"

	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"
)

// skipSleep advances script-call branches without advancing background deadline
// branches. Skipping a background sleep could cancel a request before it runs.
type skipSleep struct {
	interceptor.WorkerInterceptorBase
	env *Environment
}

func (s *skipSleep) InterceptWorkflow(_ workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	i := &skipSleepInbound{env: s.env}
	i.Next = next
	return i
}

type skipSleepInbound struct {
	interceptor.WorkflowInboundInterceptorBase
	env *Environment
}

func (i *skipSleepInbound) ExecuteWorkflow(ctx workflow.Context, in *interceptor.ExecuteWorkflowInput) (any, error) {
	return i.Next.ExecuteWorkflow(workflow.WithValue(ctx, skipSleepBranchKey{}, &skipSleepBranch{}), in)
}

func (i *skipSleepInbound) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	o := &skipSleepOutbound{env: i.env}
	o.Next = outbound
	return i.Next.Init(o)
}

type skipSleepBranchKey struct{}

type skipSleepBranch struct {
	script bool
}

type skipSleepOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
	env     *Environment
	skipped time.Duration
}

func (o *skipSleepOutbound) Go(ctx workflow.Context, name string, f func(workflow.Context)) workflow.Context {
	return o.Next.Go(ctx, name, func(ctx workflow.Context) {
		f(workflow.WithValue(ctx, skipSleepBranchKey{}, &skipSleepBranch{}))
	})
}

func markScriptSleepBranch(ctx workflow.Context) {
	if branch, ok := ctx.Value(skipSleepBranchKey{}).(*skipSleepBranch); ok {
		branch.script = true
	}
}

func (o *skipSleepOutbound) Now(ctx workflow.Context) time.Time {
	return o.Next.Now(ctx).Add(o.skipped)
}

// Sleep records no duration that is not positive, since workflow.Sleep
// returns at once for it.
func (o *skipSleepOutbound) Sleep(ctx workflow.Context, d time.Duration) error {
	branch, _ := ctx.Value(skipSleepBranchKey{}).(*skipSleepBranch)
	if branch == nil || !branch.script {
		return o.Next.Sleep(ctx, d)
	}
	if d <= 0 {
		return nil
	}
	// A real sleep fails at once in a cancelled workflow. Returning nil would
	// spin a cancelled script's wait loop without ever yielding.
	if err := ctx.Err(); err != nil {
		return err
	}
	if !workflow.IsReplaying(ctx) {
		call := Call{Name: "sleep", Args: []any{d.String()}, WorkflowID: workflow.GetInfo(ctx).WorkflowExecution.ID, Time: workflow.Now(ctx)}
		o.env.callsMu.Lock()
		o.env.calls = append(o.env.calls, call)
		o.env.callsMu.Unlock()
	}
	o.skipped += d
	return nil
}
