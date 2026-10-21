// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package ratelimiter

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestRateLimiterWorkflowCallbackRouting(t *testing.T) {
	for _, restored := range []bool{false, true} {
		name := "incoming signals"
		if restored {
			name = "restored queue"
		}
		t.Run(name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			started := env.Now()
			args := rateLimiterWorkflowArgs{RateLimit: 1}
			requests := []waitForRateLimitSignal{
				{CallbackWorkflowID: "caller", CallbackRunID: "run", RequestID: "legacy"},
				{CallbackWorkflowID: "caller", CallbackRunID: "run", RequestID: "scoped", CallbackSignalName: callPermittedSignalName + "/scoped"},
			}
			var grants []string
			for i, request := range requests {
				signalName := request.CallbackSignalName
				if signalName == "" {
					signalName = callPermittedSignalName
				}
				env.OnSignalExternalWorkflow("default-test-namespace", "caller", "run", signalName, request.RequestID).
					Return(nil).Run(func(mock.Arguments) {
					env.RegisterDelayedCallback(func() { grants = append(grants, request.RequestID) }, 0)
				}).Once()
				if restored {
					args.InProgressRequests = append(args.InProgressRequests, rateLimitRequest{
						CallbackWorkflowID: request.CallbackWorkflowID,
						CallbackRunID:      request.CallbackRunID,
						RequestID:          request.RequestID,
						CallbackSignalName: request.CallbackSignalName,
						ToRunAt:            started.Add(time.Duration(i) * time.Second),
					})
				} else {
					env.RegisterDelayedCallback(func() { env.SignalWorkflow(waitForRateLimitSignalName, request) }, 0)
				}
			}
			env.RegisterDelayedCallback(env.CancelWorkflow, 2*time.Second)
			env.ExecuteWorkflow(RateLimiterWorkflow, args)
			if err := env.GetWorkflowError(); !temporal.IsCanceledError(err) {
				t.Fatalf("limiter error = %v, want cancellation", err)
			}
			if !reflect.DeepEqual(grants, []string{"legacy", "scoped"}) {
				t.Fatalf("grants = %v, want [legacy scoped]", grants)
			}
			env.AssertExpectations(t)
		})
	}
}

func TestRateLimiterWorkflowContinueAsNewPreservesCallbacks(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.RegisterWorkflow(RateLimiterWorkflow)
	env.SetContinueAsNewSuggested(true)
	args := rateLimiterWorkflowArgs{RateLimit: 1, InProgressRequests: []rateLimitRequest{
		{CallbackWorkflowID: "caller", CallbackRunID: "run", RequestID: "queued", ToRunAt: env.Now().Add(time.Hour), CallbackSignalName: "permission/queued"},
	}}
	var rootCtx workflow.Context
	injected := false
	env.SetOnTimerScheduledListener(func(string, time.Duration) {
		if injected {
			return
		}
		injected = true
		// Run after the rollover coroutine selects its branch, before the main coroutine resumes.
		workflow.Go(rootCtx, func(ctx workflow.Context) {
			info := workflow.GetInfo(ctx)
			for _, request := range []waitForRateLimitSignal{
				{CallbackWorkflowID: "caller", CallbackRunID: "run", RequestID: "legacy"},
				{CallbackWorkflowID: "caller", CallbackRunID: "run", RequestID: "scoped", CallbackSignalName: "permission/scoped"},
			} {
				if err := workflow.SignalExternalWorkflow(ctx, info.WorkflowExecution.ID, info.WorkflowExecution.RunID, waitForRateLimitSignalName, request).Get(ctx, nil); err != nil {
					t.Errorf("buffering request before rollover: %v", err)
				}
			}
		})
	})
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		rootCtx = ctx
		return RateLimiterWorkflow(ctx, args)
	})
	var continued *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &continued) {
		t.Fatalf("workflow error = %v, want continue-as-new", err)
	}
	var next rateLimiterWorkflowArgs
	if err := converter.GetDefaultDataConverter().FromPayloads(continued.Input, &next); err != nil {
		t.Fatal(err)
	}
	var callbacks []string
	for _, request := range next.InProgressRequests {
		callbacks = append(callbacks, request.CallbackSignalName)
	}
	if !reflect.DeepEqual(callbacks, []string{"permission/queued", "", "permission/scoped"}) {
		t.Fatalf("continued callbacks = %v", callbacks)
	}
}
