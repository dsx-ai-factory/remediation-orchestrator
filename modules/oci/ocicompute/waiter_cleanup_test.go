// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ocicompute

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/neilotoole/slogt"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/signalstore"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
)

func TestHostWaiterCleansUpOnEveryExit(t *testing.T) {
	for _, tc := range []struct {
		name, exit string
		version    workflow.Version
	}{
		{"success", "success", 1},
		{"timeout", "timeout", 1},
		{"cancel", "cancel", 1},
		{"cleanup failure", "cleanup failure", 1},
		{"legacy success", "success", workflow.DefaultVersion},
		{"legacy timeout", "timeout", workflow.DefaultVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exit := tc.exit
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion("ocicompute-cleanup-host-waiter-on-exit", workflow.DefaultVersion, 1).Return(tc.version)
			rows := map[string]bool{"other-waiter": true}
			removed := 0
			env.RegisterActivityWithOptions(func(context.Context, signalstore.CreatePollerSignalArgs) (*signalstore.CreateSignalResult, error) {
				rows["waiter"] = true
				return &signalstore.CreateSignalResult{SignalName: "waiter"}, nil
			}, activity.RegisterOptions{Name: "test/create"})
			env.RegisterActivityWithOptions(func(_ context.Context, args signalstore.RemoveSignalArgs) (*signalstore.RemoveSignalResult, error) {
				removed++
				if args.SignalName != "waiter" {
					t.Fatalf("removed unrelated waiter %q", args.SignalName)
				}
				if exit == "cleanup failure" {
					return nil, temporal.NewNonRetryableApplicationError("synthetic cleanup failed", "cleanup", nil)
				}
				delete(rows, args.SignalName)
				return &signalstore.RemoveSignalResult{}, nil
			}, activity.RegisterOptions{Name: "test/remove"})
			m := &Module{
				createComputeHostSignalFn: signalstore.CreatePollerSignalFunc(temporalutil.NewExecuteActivityFunc[signalstore.CreatePollerSignalArgs, signalstore.CreateSignalResult]("test", "create", nil, temporalutil.DefaultFastTimeout)),
				removeComputeHostSignalFn: signalstore.RemovePollerSignalFunc(temporalutil.NewExecuteActivityFunc[signalstore.RemoveSignalArgs, signalstore.RemoveSignalResult]("test", "remove", nil, temporalutil.DefaultFastTimeout)),
			}
			if exit == "success" || exit == "cleanup failure" {
				env.RegisterDelayedCallback(func() { env.SignalWorkflow("waiter", nil) }, time.Second)
			}
			if exit == "cancel" {
				env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
			}
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				err := m.waitForAvailableComputeHost(ctx, slogt.New(t), "compartment", "fabric")
				expectedRemovals := 1
				if tc.version == workflow.DefaultVersion && exit == "timeout" {
					expectedRemovals = 0
				}
				if removed != expectedRemovals {
					t.Errorf("cleanup calls before completion=%d, want %d", removed, expectedRemovals)
				}
				if !rows["other-waiter"] {
					t.Error("unrelated waiter removed")
				}
				if exit != "cleanup failure" && (tc.version != workflow.DefaultVersion || exit != "timeout") && rows["waiter"] {
					t.Error("waiter remains before workflow completion")
				}
				return err
			})
			err := env.GetWorkflowError()
			switch exit {
			case "success":
				if err != nil {
					t.Fatal(err)
				}
			case "cancel":
				if !temporal.IsCanceledError(err) {
					t.Fatalf("cancellation error=%v", err)
				}
			case "timeout":
				var app *temporal.ApplicationError
				if !errors.As(err, &app) || app.Message() != "wait for compute host timed out" {
					t.Fatalf("timeout error=%v", err)
				}
			case "cleanup failure":
				var app *temporal.ApplicationError
				if !errors.As(err, &app) || !strings.Contains(err.Error(), "synthetic cleanup failed") {
					t.Fatalf("cleanup error=%v", err)
				}
			}
		})
	}
}
