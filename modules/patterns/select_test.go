// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package patterns

import (
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestSelectTimerCancellation(t *testing.T) {
	for _, source := range []string{"deadline", "timeout"} {
		for _, state := range []string{"expires", "canceled"} {
			canceled := state != "expires"
			name := source + "/" + state
			t.Run(name, func(t *testing.T) {
				env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
				if state == "canceled" {
					env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
				}
				handlerCalled := false
				env.ExecuteWorkflow(func(ctx workflow.Context) (any, error) {
					var eventSource EventSourceProvider = Timeout(time.Hour)
					if source == "deadline" {
						eventSource = &DeadlineEventSource{future: workflow.NewTimer(ctx, time.Hour)}
					}
					return Select(ctx, []*Conditional{{
						When: NewConstant(eventSource),
						Then: ExpressionFunc(func(workflow.Context, *Precursor) (any, error) {
							handlerCalled = true
							return "marker", nil
						}),
					}}, &Options{}).Value(ctx, nil)
				})
				err := env.GetWorkflowError()
				if canceled {
					if !temporal.IsCanceledError(err) {
						t.Fatalf("workflow error = %v, want cancellation", err)
					}
					if handlerCalled {
						t.Fatal("timer handler ran after cancellation")
					}
					return
				}
				if err != nil {
					t.Fatalf("workflow failed: %v", err)
				}
				var result string
				if err := env.GetWorkflowResult(&result); err != nil {
					t.Fatal(err)
				}
				if !handlerCalled || result != "marker" {
					t.Fatalf("handler called = %v, result = %q, want marker", handlerCalled, result)
				}
			})
		}
	}
}

func TestSelectCanceledReadyDeadlineVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version workflow.Version
	}{
		{name: "legacy", version: workflow.DefaultVersion},
		{name: "cancellation_propagated", version: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.OnGetVersion("patterns-select-cancellation", workflow.DefaultVersion, 1).Return(tc.version)
			handlerCalled := false
			env.ExecuteWorkflow(func(ctx workflow.Context) (any, error) {
				ctx, cancel := workflow.WithCancel(ctx)
				future, setter := workflow.NewFuture(ctx)
				// Model a timer cancellation already delivered before selection resumes.
				setter.SetError(workflow.ErrCanceled)
				cancel()
				return Select(ctx, []*Conditional{{
					When: NewConstant(&DeadlineEventSource{future: future}),
					Then: ExpressionFunc(func(workflow.Context, *Precursor) (any, error) {
						handlerCalled = true
						return "marker", nil
					}),
				}}, &Options{}).Value(ctx, nil)
			})
			err := env.GetWorkflowError()
			if tc.version == workflow.DefaultVersion {
				if err != nil || !handlerCalled {
					t.Fatalf("legacy error = %v, handler called = %v, want successful dispatch", err, handlerCalled)
				}
			} else if !temporal.IsCanceledError(err) || handlerCalled {
				t.Fatalf("error = %v, handler called = %v, want cancellation without dispatch", err, handlerCalled)
			}
			env.AssertExpectations(t)
		})
	}
}
