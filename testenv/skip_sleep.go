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
	"time"

	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"
)

// skipSleep makes every workflow sleep return at once and move the
// execution's time forward by its duration, recording each sleep as a "sleep"
// call. Nothing else in the workflow runs during a sleep, and timers stay real.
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

func (i *skipSleepInbound) Init(outbound interceptor.WorkflowOutboundInterceptor) error {
	o := &skipSleepOutbound{env: i.env}
	o.Next = outbound
	return i.Next.Init(o)
}

type skipSleepOutbound struct {
	interceptor.WorkflowOutboundInterceptorBase
	env     *Environment
	skipped time.Duration
}

func (o *skipSleepOutbound) Now(ctx workflow.Context) time.Time {
	return o.Next.Now(ctx).Add(o.skipped)
}

// Sleep records no duration that is not positive, since workflow.Sleep
// returns at once for it.
func (o *skipSleepOutbound) Sleep(ctx workflow.Context, d time.Duration) error {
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
