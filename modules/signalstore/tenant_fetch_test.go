// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package signalstore

import (
	"context"
	"errors"
	"strings"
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
)

func TestTemplatesUseTenantAwareFetch(t *testing.T) {
	tenantfetchtest.AssertFS(t, templateFS)
}

// TestRemoveRunSignalsRemovesExhaustedWaiter checks that closing cleanup
// removes a waiter after the poller has used all its delivery attempts.
func TestRemoveRunSignalsRemovesExhaustedWaiter(t *testing.T) {
	ctx := t.Context()
	client := store.New(dbtest.NewMaestroTestDB(t))
	id, err := client.Create(ctx, "kind", "workflow", "run", nil)
	if err != nil {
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
	left, err := client.Get(ctx, store.WithRunID("run"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("%d waiters remain after closing cleanup", len(left))
	}
}

// TestCleanupWorkflowFencedInFlight retires a run, as a plain restart does,
// while its remote cleanup waits on the query or on a removal. The current
// version removes the remaining waiters in one trusted local activity; a
// history from before it replays the refused remote removals.
func TestCleanupWorkflowFencedInFlight(t *testing.T) {
	const workflowName = "signalstore-fenced-cleanup-test"
	refused := errors.New("refused by the test fence")
	for _, tc := range []struct {
		name    string
		during  string
		version workflow.Version
	}{
		{"query current", "query", 1},
		{"query default", "query", workflow.DefaultVersion},
		{"removal current", "removal", 1},
		{"removal default", "removal", workflow.DefaultVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fenced atomic.Bool
			var remoteRemovals, localCleanups int
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			var options worker.Options
			options.Interceptors = append(options.Interceptors, temporalutil.CommandFenceInterceptor(workflowName))
			env.SetWorkerOptions(options)
			env.RegisterActivityWithOptions(func(context.Context, querySignalsArgs) (*querySignalsResult, error) {
				if tc.during == "query" {
					fenced.Store(true)
				}
				return &querySignalsResult{Signals: []Signal{{ID: uuid.New()}, {ID: uuid.New()}}}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityNameQuerySignals})
			env.RegisterActivityWithOptions(func(context.Context, RemoveSignalArgs) (*RemoveSignalResult, error) {
				remoteRemovals++
				if tc.during == "removal" {
					fenced.Store(true)
				}
				return &RemoveSignalResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + ActivityNameRemoveSignal})
			env.RegisterActivityWithOptions(func(context.Context, temporalutil.LocalActivityInput[removeRunSignalsArgs]) (*removeRunSignalsResult, error) {
				localCleanups++
				return &removeRunSignalsResult{}, nil
			}, activity.RegisterOptions{Name: ModuleName + "/" + activityNameRemoveRunSignalsOnClose})
			m := &Module{
				querySignalsFn: temporalutil.NewExecuteActivityFunc[querySignalsArgs, querySignalsResult](
					ModuleName, ActivityNameQuerySignals, nil, temporalutil.DefaultFastTimeout),
				removeSignalFn: temporalutil.NewExecuteActivityFunc[RemoveSignalArgs, RemoveSignalResult](
					ModuleName, ActivityNameRemoveSignal, nil, temporalutil.DefaultFastTimeout),
				removeRunSignalsLocal: temporalutil.NewClosingCleanupActivity[removeRunSignalsArgs, removeRunSignalsResult](
					ModuleName, activityNameRemoveRunSignalsOnClose),
			}
			env.RegisterWorkflowWithOptions(func(ctx workflow.Context) error {
				ctx = temporalutil.WithCommandFence(ctx, func() error {
					if fenced.Load() {
						return refused
					}
					return nil
				})
				return m.CleanupWorkflow(ctx)
			}, workflow.RegisterOptions{Name: workflowName})
			env.OnGetVersion(fencedDuringCleanupVersion, workflow.DefaultVersion, 1).Return(tc.version)
			env.ExecuteWorkflow(workflowName)

			err := env.GetWorkflowError()
			wantRemote := 0
			if tc.during == "removal" {
				wantRemote = 1
			}
			if tc.version == workflow.DefaultVersion {
				if !fenced.Load() {
					t.Errorf("%s activity did not raise the fence", tc.during)
				}
				if err == nil || !strings.Contains(err.Error(), refused.Error()) {
					t.Errorf("cleanup error = %v, want fence refusal %q", err, refused)
				}
				if localCleanups != 0 {
					t.Errorf("local cleanups = %d, want 0", localCleanups)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if localCleanups != 1 {
					t.Errorf("local cleanups = %d, want 1", localCleanups)
				}
			}
			if remoteRemovals != wantRemote {
				t.Errorf("remote removals = %d, want %d", remoteRemovals, wantRemote)
			}
		})
	}
}
