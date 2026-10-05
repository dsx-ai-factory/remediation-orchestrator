// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package testenv

import (
	"context"
	"math"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// ActivityHook runs before every activity attempt the worker executes. An
// error fails that attempt, so the activity's retry policy applies to it.
type ActivityHook func(ctx context.Context, activity string, attempt int32, args []any) error

type activityHook struct {
	interceptor.WorkerInterceptorBase
	hook ActivityHook
}

func (a *activityHook) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	i := &activityHookInbound{hook: a.hook}
	i.Next = next
	return i
}

type activityHookInbound struct {
	interceptor.ActivityInboundInterceptorBase
	hook ActivityHook
}

func (i *activityHookInbound) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (any, error) {
	info := activity.GetInfo(ctx)
	if err := i.hook(ctx, info.ActivityType.Name, info.Attempt, in.Args); err != nil {
		return nil, err
	}
	return i.Next.ExecuteActivity(ctx, in)
}

// retryScale divides every retry wait, so an activity runs through its retry
// policy in a thousandth of the time.
const retryScale = 1000

// shortRetries shortens the retry waits of every activity.
type shortRetries struct {
	interceptor.WorkerInterceptorBase
}

func (s *shortRetries) InterceptWorkflow(_ workflow.Context, next interceptor.WorkflowInboundInterceptor) interceptor.WorkflowInboundInterceptor {
	i := &shortRetriesInbound{}
	i.Next = next
	return i
}

type shortRetriesInbound struct {
	interceptor.WorkflowInboundInterceptorBase
}

func (i *shortRetriesInbound) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	o := &shortRetriesOutbound{}
	o.Next = outbound
	return i.Next.Init(o)
}

type shortRetriesOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
}

func (o *shortRetriesOutbound) ExecuteActivity(ctx workflow.Context, activityType string, args ...any) workflow.Future {
	options := workflow.GetActivityOptions(ctx)
	policy := temporal.RetryPolicy{}
	if options.RetryPolicy != nil {
		policy = *options.RetryPolicy
	}
	// Temporal's defaults.
	if policy.InitialInterval == 0 {
		policy.InitialInterval = time.Second
	}
	if policy.BackoffCoefficient == 0 {
		policy.BackoffCoefficient = 2
	}
	if policy.MaximumInterval == 0 {
		policy.MaximumInterval = 100 * policy.InitialInterval
	}
	// The schedule-to-close timeout also bounds attempts that run slowly, so it
	// stays; the attempts the real waits fit into it stop the retries instead.
	if attempts := attemptsWithin(policy, options.ScheduleToCloseTimeout); attempts > 0 && (policy.MaximumAttempts == 0 || attempts < policy.MaximumAttempts) {
		policy.MaximumAttempts = attempts
	}
	policy.InitialInterval /= retryScale
	policy.MaximumInterval /= retryScale
	return o.Next.ExecuteActivity(workflow.WithRetryPolicy(ctx, policy), activityType, args...)
}

// attemptsWithin counts the attempts whose waits fit into timeout, or 0 when
// there is no timeout.
func attemptsWithin(policy temporal.RetryPolicy, timeout time.Duration) int32 {
	if timeout <= 0 {
		return 0
	}
	attempts := int32(1)
	wait := policy.InitialInterval
	for elapsed := wait; elapsed <= timeout && attempts < math.MaxInt32; elapsed += wait {
		attempts++
		wait = min(time.Duration(float64(wait)*policy.BackoffCoefficient), policy.MaximumInterval)
	}
	return attempts
}
