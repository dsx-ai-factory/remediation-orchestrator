// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"sync"

	"go.temporal.io/sdk/interceptor"
)

// Track actual handler returns, which may outlive Temporal worker.Stop.
type activityDrain struct {
	interceptor.WorkerInterceptorBase
	mu       sync.Mutex
	active   int
	stopping bool
	idle     chan struct{}
}

func (d *activityDrain) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	return &activityDrainInbound{ActivityInboundInterceptorBase: interceptor.ActivityInboundInterceptorBase{Next: next}, drain: d}
}

type activityDrainInbound struct {
	interceptor.ActivityInboundInterceptorBase
	drain *activityDrain
}

func (i *activityDrainInbound) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (any, error) {
	d := i.drain
	d.mu.Lock()
	if d.stopping {
		d.mu.Unlock()
		return nil, context.Canceled
	}
	if d.active == 0 {
		d.idle = make(chan struct{})
	}
	d.active++
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.active--
		if d.active == 0 {
			close(d.idle)
		}
	}()
	return i.Next.ExecuteActivity(ctx, in)
}

func (d *activityDrain) wait(ctx context.Context) error {
	d.mu.Lock()
	d.stopping = true
	active, idle := d.active, d.idle
	d.mu.Unlock()
	if active == 0 {
		return nil
	}
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
