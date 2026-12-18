// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package worker

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporaltest"
)

func TestRunInterrupt(t *testing.T) {
	server := temporaltest.SetupInProcessTestTemporal(t)
	t.Cleanup(server.Shutdown)

	for _, beforeStart := range []bool{true, false} {
		name := "after startup"
		if beforeStart {
			name = "before startup"
		}
		t.Run(name, func(t *testing.T) {
			w := NewTemporalWorker(server.GetClient(), t.Name())
			w.RegisterWorkflow("test", func(workflow.Context) error { return nil })
			interruptCh := make(chan any)
			interrupt := sync.OnceFunc(func() { close(interruptCh) })
			if beforeStart {
				interrupt()
			}

			done := make(chan struct{})
			var runErr error
			go func() {
				runErr = w.Run(interruptCh)
				close(done)
			}()
			t.Cleanup(func() {
				interrupt()
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Error("worker did not stop after interruption")
				}
			})

			if !beforeStart {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				run, err := server.GetClient().ExecuteWorkflow(ctx, client.StartWorkflowOptions{
					TaskQueue: w.TaskQueue(),
				}, "test")
				if err != nil {
					t.Fatal(err)
				}
				if err := run.Get(ctx, nil); err != nil {
					t.Fatal(err)
				}
				interrupt()
			}
			select {
			case <-done:
				if runErr != nil {
					t.Fatalf("Run() returned %v", runErr)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Run() did not return after interruption")
			}
		})
	}
}

func TestWithTaskPollerAutoscaling(t *testing.T) {
	pollerRange := worker.PollerBehaviorAutoscalingOptions{
		MinimumNumberOfPollers: 1,
		InitialNumberOfPollers: 2,
		MaximumNumberOfPollers: 5,
	}

	t.Run("workflow and activity pollers share the range", func(t *testing.T) {
		var options worker.Options
		WithTaskPollerAutoscaling(pollerRange)(&options)

		want := worker.NewPollerBehaviorAutoscaling(pollerRange)
		if !reflect.DeepEqual(options.WorkflowTaskPollerBehavior, want) {
			t.Errorf("WorkflowTaskPollerBehavior = %#v, want %#v", options.WorkflowTaskPollerBehavior, want)
		}
		if !reflect.DeepEqual(options.ActivityTaskPollerBehavior, want) {
			t.Errorf("ActivityTaskPollerBehavior = %#v, want %#v", options.ActivityTaskPollerBehavior, want)
		}
		// The SDK panics when a fixed poller count is set alongside a poller behavior.
		if options.MaxConcurrentWorkflowTaskPollers != 0 || options.MaxConcurrentActivityTaskPollers != 0 {
			t.Errorf("fixed poller counts = (%d, %d), want unset",
				options.MaxConcurrentWorkflowTaskPollers, options.MaxConcurrentActivityTaskPollers)
		}
	})

	t.Run("worker runs workflow and activity tasks", func(t *testing.T) {
		server := temporaltest.SetupInProcessTestTemporal(t)
		t.Cleanup(server.Shutdown)

		w := NewTemporalWorker(server.GetClient(), t.Name(), WithTaskPollerAutoscaling(pollerRange))
		w.RegisterActivity("greet", func(context.Context) (string, error) { return "hello", nil })
		w.RegisterWorkflow("greeter", func(ctx workflow.Context) (string, error) {
			ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 10 * time.Second})
			var greeting string
			err := workflow.ExecuteActivity(ctx, "greet").Get(ctx, &greeting)
			return greeting, err
		})
		stop, err := w.Start()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(stop)

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		run, err := server.GetClient().ExecuteWorkflow(ctx, client.StartWorkflowOptions{TaskQueue: w.TaskQueue()}, "greeter")
		if err != nil {
			t.Fatal(err)
		}
		var greeting string
		if err := run.Get(ctx, &greeting); err != nil {
			t.Fatal(err)
		}
		if greeting != "hello" {
			t.Fatalf("workflow result = %q, want %q", greeting, "hello")
		}
	})
}
