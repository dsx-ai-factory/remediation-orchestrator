// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package signalstore

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	store "github.com/dsx-ai-factory/remediation-orchestrator/sdk/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantfetchtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker/workertest"
)

func TestTemplatesUseTenantAwareFetch(t *testing.T) {
	tenantfetchtest.AssertFS(t, templateFS)
}

// TestRemoveRunSignalsRemovesExhaustedWaiter checks that closing cleanup
// removes a waiter after the poller has used all its delivery attempts, and
// leaves the waiter of another run of the same workflow. A remote removal of
// the same waiter that the old worker completes only after the closing
// cleanup, as one a cancelled run stopped waiting for can, also succeeds and
// deletes nothing more.
func TestRemoveRunSignalsRemovesExhaustedWaiter(t *testing.T) {
	ctx := t.Context()
	client := store.New(dbtest.NewMaestroTestDB(t))
	id, err := client.Create(ctx, "kind", "workflow", "run", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Create(ctx, "kind", "workflow", "other-run", nil); err != nil {
		t.Fatal(err)
	}
	// The poller's default query stops returning a waiter after five attempts.
	for range 5 {
		if err = client.Mark(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	m := &Module{Client: client}
	visible, err := m.querySignals(ctx, querySignalsArgs{WorkflowIDs: []string{"workflow"}, RunIDs: []string{"run"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(visible) != 0 {
		t.Fatalf("default query returned %d exhausted waiters, want 0", len(visible))
	}
	result, err := m.removeRunSignals(ctx, removeRunSignalsArgs{WorkflowID: "workflow", RunID: "run"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Removed != 1 {
		t.Errorf("Removed = %d, want 1", result.Removed)
	}
	absent := func(when string) {
		t.Helper()
		left, getErr := client.Get(ctx, store.WithRunID("run"))
		if getErr != nil {
			t.Fatal(getErr)
		}
		if len(left) != 0 {
			t.Fatalf("%d waiters remain %s", len(left), when)
		}
	}
	absent("after closing cleanup")
	if _, err = m.removeSignalActivity(ctx, RemoveSignalArgs{SignalName: id}); err != nil {
		t.Fatalf("late remote removal: %v", err)
	}
	absent("after the late remote removal")
	other, err := client.Get(ctx, store.WithRunID("other-run"))
	if err != nil {
		t.Fatal(err)
	}
	if len(other) != 1 {
		t.Fatalf("%d waiters of another run remain after closing cleanup, want 1", len(other))
	}
}

// TestCleanupWorkflowFencedInFlight retires a run, as a plain restart does,
// while its remote cleanup runs the query or a removal, which raises the
// fence. The cleanup then removes the remaining waiters in one trusted local
// activity.
func TestCleanupWorkflowFencedInFlight(t *testing.T) {
	const workflowName = "signalstore-fenced-cleanup-test"
	for _, during := range []string{"query", "removal"} {
		t.Run(during, func(t *testing.T) {
			var fenced atomic.Bool
			var queries, remoteRemovals, localCleanups int
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var options worker.Options
			options.Interceptors = append(options.Interceptors, temporalutil.CommandFenceInterceptor(workflowName))
			env.SetWorkerOptions(options)
			env.RegisterActivityWithOptions(func(context.Context, querySignalsArgs) (*querySignalsResult, error) {
				queries++
				if during == "query" {
					fenced.Store(true)
				}
				return &querySignalsResult{Signals: []Signal{{ID: uuid.New()}, {ID: uuid.New()}}}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityNameQuerySignals})
			env.RegisterActivityWithOptions(func(context.Context, RemoveSignalArgs) (*RemoveSignalResult, error) {
				remoteRemovals++
				if during == "removal" {
					fenced.Store(true)
				}
				return &RemoveSignalResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityNameRemoveSignal})
			env.RegisterActivityWithOptions(func(context.Context, temporalutil.LocalActivityInput[removeRunSignalsArgs]) (*removeRunSignalsResult, error) {
				localCleanups++
				return &removeRunSignalsResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + activityNameRemoveRunSignalsOnClose})
			// New must wire every activity the cleanup schedules; the
			// environment above supplies their implementations.
			m := New(&ModuleConfig{}, workertest.NewRecordingWorker(), nil, nil, "")
			env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
				ctx = temporalutil.WithCommandFence(ctx, func() error {
					if fenced.Load() {
						return errors.New("refused by the test fence")
					}
					return nil
				})
				return m.CleanupWorkflow(ctx)
			}, workflow.RegisterOptions{Name: workflowName})
			env.ExecuteWorkflow(workflowName)

			if err := env.GetWorkflowError(); err != nil {
				t.Fatal(err)
			}
			wantRemote := 0
			if during == "removal" {
				wantRemote = 1
			}
			if queries != 1 || remoteRemovals != wantRemote || localCleanups != 1 {
				t.Errorf("%d queries, %d remote removals and %d local cleanups ran, want 1, %d and 1", queries, remoteRemovals, localCleanups, wantRemote)
			}
		})
	}
}
