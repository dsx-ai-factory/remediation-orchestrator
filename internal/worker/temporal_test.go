// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package worker

import (
	"context"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/temporaltest"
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
