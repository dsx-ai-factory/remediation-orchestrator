// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package nexus

import (
	"time"

	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexusdiscovery"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/nexuslifecycle"
)

const (
	DiscoveryWorkflowID  = nexusdiscovery.WorkflowID
	discoveryRegister    = "register"
	discoveryFlush       = "flush"
	discoveryQueryName   = "discovery"
	nexusDiscoveryBudget = 4 * time.Hour
)

type discoveryService struct {
	Service  nexuslifecycle.Service
	Result   nexusdiscovery.LookupResult
	Deadline time.Time
	Next     time.Time
	Delay    time.Duration
}

type discoveryState struct {
	Services   []discoveryService
	Generation int64
	Flushes    map[string]int64
}

type discoveryQuery struct {
	Service   nexuslifecycle.Service
	RequestID string
}

type discoveryReply struct {
	Registered bool
	Result     nexusdiscovery.LookupResult
	Generation int64
}

type discoveryCompletion struct {
	Index       int
	Generation  int64
	Description nexusdiscovery.Description
	Err         error
}

// discoveryWorkflow is explicitly global and only started by a live Nexus module.
// State survives worker replacement and continue-as-new. No tenant config is read
// by the workflow: opted-in modules supply their already parsed registrations.
func discoveryWorkflow(ctx workflow.Context, state discoveryState) error {
	if state.Flushes == nil {
		state.Flushes = map[string]int64{}
	}
	if err := workflow.SetQueryHandler(ctx, discoveryQueryName, func(in discoveryQuery) (discoveryReply, error) {
		out := discoveryReply{Generation: state.Flushes[in.RequestID]}
		for _, entry := range state.Services {
			if entry.Service == in.Service {
				out.Registered = true
				out.Result = entry.Result
				break
			}
		}
		return out, nil
	}); err != nil {
		return err
	}
	registrations := workflow.GetSignalChannel(ctx, discoveryRegister)
	flushes := workflow.GetSignalChannel(ctx, discoveryFlush)
	completed := workflow.NewBufferedChannel(ctx, 4)
	running := map[int]workflow.CancelFunc{}
	register := func(services []nexuslifecycle.Service) {
		for _, svc := range services {
			found := false
			for _, entry := range state.Services {
				if entry.Service == svc {
					found = true
					break
				}
			}
			if !found {
				state.Services = append(state.Services, discoveryService{Service: svc, Deadline: workflow.Now(ctx).Add(nexusDiscoveryBudget), Delay: time.Second})
			}
		}
	}
	flush := func(id string) {
		if _, exists := state.Flushes[id]; exists {
			return
		}
		state.Generation++
		state.Flushes[id] = state.Generation
		for i := range state.Services {
			if cancel := running[i]; cancel != nil {
				cancel()
			}
			state.Services[i].Result = nexusdiscovery.LookupResult{}
			state.Services[i].Deadline = workflow.Now(ctx).Add(nexusDiscoveryBudget)
			state.Services[i].Next = time.Time{}
			state.Services[i].Delay = time.Second
		}
	}
	for {
		// Drain accepted signals before carrying state into a new execution.
		var services []nexuslifecycle.Service
		for registrations.ReceiveAsync(&services) {
			register(services)
		}
		var id string
		for flushes.ReceiveAsync(&id) {
			flush(id)
		}
		rotate := workflow.GetInfo(ctx).GetContinueAsNewSuggested()
		if rotate {
			for i := range state.Services {
				if cancel := running[i]; cancel != nil {
					cancel()
				}
			}
			if len(running) == 0 {
				return workflow.NewContinueAsNewError(ctx, DiscoveryWorkflowID, state)
			}
		}
		now := workflow.Now(ctx)
		wait := nexusDiscoveryBudget
		needsTimer := false
		if !rotate {
			for i := range state.Services {
				entry := &state.Services[i]
				if entry.Result.Ready || entry.Result.Exhausted {
					continue
				}
				if !now.Before(entry.Deadline) {
					entry.Result.Exhausted = true
					if cancel := running[i]; cancel != nil {
						cancel()
					}
					continue
				}
				needsTimer = true
				wait = min(wait, entry.Deadline.Sub(now))
				if running[i] != nil {
					continue
				}
				if now.Before(entry.Next) {
					wait = min(wait, entry.Next.Sub(now))
					continue
				}
				if len(running) >= 4 {
					continue
				}
				jobCtx, cancel := workflow.WithCancel(ctx)
				running[i] = cancel
				index, generation, svc := i, state.Generation, entry.Service
				workflow.Go(jobCtx, func(jobCtx workflow.Context) {
					description, err := discoverService(jobCtx, svc.Endpoint, svc.Name)
					completed.SendAsync(discoveryCompletion{Index: index, Generation: generation, Description: description, Err: err})
				})
			}
		}
		selector := workflow.NewSelector(ctx)
		selector.AddReceive(ctx.Done(), func(workflow.ReceiveChannel, bool) {})
		selector.AddReceive(registrations, func(ch workflow.ReceiveChannel, _ bool) {
			var services []nexuslifecycle.Service
			ch.Receive(ctx, &services)
			register(services)
		})
		selector.AddReceive(flushes, func(ch workflow.ReceiveChannel, _ bool) { var id string; ch.Receive(ctx, &id); flush(id) })
		selector.AddReceive(completed, func(ch workflow.ReceiveChannel, _ bool) {
			var done discoveryCompletion
			ch.Receive(ctx, &done)
			running[done.Index]()
			delete(running, done.Index)
			if done.Generation != state.Generation || rotate {
				return
			}
			entry := &state.Services[done.Index]
			if entry.Result.Exhausted {
				return
			}
			if done.Err == nil {
				entry.Result = nexusdiscovery.LookupResult{Ready: true, Description: done.Description}
			} else {
				entry.Next = workflow.Now(ctx).Add(entry.Delay)
				entry.Delay = min(2*entry.Delay, 30*time.Second)
			}
		})
		timerCtx, cancelTimer := workflow.WithCancel(ctx)
		if needsTimer {
			selector.AddFuture(workflow.NewTimer(timerCtx, wait), func(workflow.Future) {})
		}
		selector.Select(ctx)
		cancelTimer()
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}
