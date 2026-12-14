// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package testenv

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/moduleloader"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
)

func TestServicesDrainActivityHandlersBeforeRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	pg, configErr := dbtest.PostgresConfig(true)
	if configErr != nil {
		t.Fatal(configErr)
	}
	services, servicesErr := NewServices(ctx, slogt.New(t), ServicesConfig{TestName: t.Name(), PostgreSQL: pg})
	if servicesErr != nil {
		if services != nil {
			services.Close()
		}
		t.Fatal(servicesErr)
	}
	started, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	var first, second *Environment
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
		for _, env := range []*Environment{first, second} {
			if env != nil {
				if err := env.Close(); err != nil {
					t.Error(err)
				}
			}
		}
		if err := services.Close(); err != nil {
			t.Error(err)
		}
	})
	start := func(replacement bool) (*Environment, error) {
		return New(ctx, slogt.New(t), Config{
			TestName: t.Name(), Services: services, ActivityDrainTimeout: 30 * time.Millisecond,
			SetupEnvBeforeWorkerStartHook: func(env *Environment) error {
				env.TemporalWorker.RegisterActivity("held", func(activityCtx context.Context) (string, error) {
					if replacement {
						return "replacement", nil
					}
					close(started)
					<-activityCtx.Done()
					<-release
					if err := env.Pool.Ping(context.Background()); err != nil {
						return "", err
					}
					close(finished)
					return "", activityCtx.Err()
				})
				env.TemporalWorker.RegisterWorkflow("held", func(wctx workflow.Context) (string, error) {
					wctx = workflow.WithActivityOptions(wctx, workflow.ActivityOptions{StartToCloseTimeout: 5 * time.Second})
					var result string
					err := workflow.ExecuteActivity(wctx, "held").Get(wctx, &result)
					return result, err
				})
				return nil
			},
		})
	}
	firstEnv, firstErr := start(false)
	first = firstEnv
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	tc := services.TemporalService.GetClient()
	run, runErr := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{TaskQueue: first.TemporalWorker.TaskQueue()}, "held")
	if runErr != nil {
		t.Fatal(runErr)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := first.Close(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close with an unwinding activity = %v", err)
	}
	if first.closed || services.applications != 1 {
		t.Fatalf("shutdown released activity resources: closed=%v leases=%d", first.closed, services.applications)
	}
	if err := first.Pool.Ping(ctx); err != nil {
		t.Fatalf("pool closed before handler returned: %v", err)
	}
	if err := services.Close(); err == nil {
		t.Fatal("services closed while handler was unwinding")
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if services.applications != 0 {
		t.Fatalf("drained application kept %d leases", services.applications)
	}
	if err := tc.TerminateWorkflow(ctx, run.GetID(), run.GetRunID(), "shutdown regression complete"); err != nil {
		t.Fatal(err)
	}
	secondEnv, secondErr := start(true)
	second = secondEnv
	if secondErr != nil {
		t.Fatal(secondErr)
	}
	replacement, replacementErr := tc.ExecuteWorkflow(ctx, client.StartWorkflowOptions{TaskQueue: second.TemporalWorker.TaskQueue()}, "held")
	if replacementErr != nil {
		t.Fatal(replacementErr)
	}
	var result string
	if err := replacement.Get(ctx, &result); err != nil || result != "replacement" {
		t.Fatalf("replacement result=%q error=%v", result, err)
	}
}

func TestServicesBootstrapBuffersInProgressReconciliation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	pg, configErr := dbtest.PostgresConfig(true)
	if configErr != nil {
		t.Fatal(configErr)
	}
	services, servicesErr := NewServices(ctx, slogt.New(t), ServicesConfig{TestName: t.Name(), PostgreSQL: pg})
	if servicesErr != nil {
		if services != nil {
			services.Close()
		}
		t.Fatal(servicesErr)
	}
	var first, second *Environment
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
		for _, env := range []*Environment{first, second} {
			if env != nil {
				if err := env.Close(); err != nil {
					t.Error(err)
				}
			}
		}
		if err := services.Close(); err != nil {
			t.Error(err)
		}
	})
	firstEnv, firstErr := New(ctx, slogt.New(t), Config{TestName: t.Name(), Services: services})
	first = firstEnv
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	// Stop polling before triggering so the old scheduled execution survives shutdown.
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	tc := services.TemporalService.GetClient()
	oldRun, triggerErr := temporaltest.TriggerScheduledWorkflow(ctx, tc, moduleloader.SyncModuleSchedulesScheduleID, client.ScheduleTriggerOptions{Overlap: enums.SCHEDULE_OVERLAP_POLICY_BUFFER_ONE})
	if triggerErr != nil {
		t.Fatal(triggerErr)
	}
	resumed := make(chan struct{})
	var once sync.Once
	type result struct {
		env *Environment
		err error
	}
	ready := make(chan result, 1)
	go func() {
		env, err := New(ctx, slogt.New(t), Config{
			TestName: t.Name(), Services: services,
			ActivityHook: func(activityCtx context.Context, activityName string, _ int32, _ []any) error {
				if strings.HasSuffix(activityName, "/list_active_tenants") {
					// The first old activity keeps its reconciliation open while bootstrap queues a new one.
					blocked := false
					once.Do(func() { blocked = true; close(resumed) })
					if blocked {
						select {
						case <-release:
						case <-activityCtx.Done():
							return activityCtx.Err()
						}
					}
				}
				return nil
			},
		})
		ready <- result{env, err}
	}()
	select {
	case <-resumed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case r := <-ready:
		second = r.env
		t.Fatalf("bootstrap returned before old reconciliation completed: %v", r.err)
	default:
	}
	// Observe the queued trigger itself before releasing the old reconciliation.
	// This makes the regression fail under SKIP even if the worker starts quickly.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		description, describeErr := tc.WorkflowService().DescribeSchedule(ctx, &workflowservice.DescribeScheduleRequest{
			Namespace: services.TemporalService.GetNamespace(), ScheduleId: moduleloader.SyncModuleSchedulesScheduleID,
		})
		if describeErr != nil {
			t.Fatal(describeErr)
		}
		if description.GetInfo().GetBufferSize() > 0 {
			break
		}
		select {
		case r := <-ready:
			second = r.env
			t.Fatalf("bootstrap returned without buffering: %v", r.err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case r := <-ready:
		second = r.env
		if r.err != nil {
			t.Fatal(r.err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := oldRun.Get(ctx, nil); err != nil {
		t.Fatal(err)
	}
	description, describeErr := tc.ScheduleClient().GetHandle(ctx, moduleloader.SyncModuleSchedulesScheduleID).Describe(ctx)
	if describeErr != nil {
		t.Fatal(describeErr)
	}
	if len(description.Info.RecentActions) < 3 {
		t.Fatalf("replacement bootstrap did not start its queued reconciliation: %+v", description.Info)
	}
}
