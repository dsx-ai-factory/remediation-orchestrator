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
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestRequirePermission(t *testing.T) {
	for _, test := range []struct {
		name         string
		grant        bool
		signalError  error
		cancel       bool
		legacy       bool
		sharedGrant  bool
		wantError    string
		wantDuration time.Duration
	}{
		{name: "matching grant", grant: true, wantDuration: time.Second},
		{name: "legacy matching grant", grant: true, legacy: true, wantDuration: time.Second},
		{name: "shared grant cannot admit new request", sharedGrant: true, wantError: "timed out", wantDuration: 10 * time.Minute},
		{name: "missing grant", wantError: "timed out", wantDuration: 10 * time.Minute},
		{name: "limiter unavailable", signalError: errors.New("unavailable"), wantError: "request rate-limit permission"},
		{name: "canceled wait", cancel: true, wantError: "canceled", wantDuration: time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			if test.legacy {
				env.OnGetVersion(requestScopedPermissionVersion, workflow.DefaultVersion, workflow.Version(1)).Return(workflow.DefaultVersion)
			}
			env.OnSignalExternalWorkflow("default-test-namespace", "limiter", "", waitForRateLimitSignalName, mock.Anything).
				Return(test.signalError).Run(func(args mock.Arguments) {
				request := args.Get(4).(waitForRateLimitSignal)
				signalName := request.CallbackSignalName
				if test.legacy {
					if signalName != "" {
						t.Error("legacy caller changed its callback signal")
					}
					signalName = callPermittedSignalName
				}
				if test.grant {
					env.RegisterDelayedCallback(func() { env.SignalWorkflow(signalName, "another-request") }, 0)
					env.RegisterDelayedCallback(func() { env.SignalWorkflow(signalName, request.RequestID) }, time.Second)
				}
				if test.sharedGrant {
					env.RegisterDelayedCallback(func() { env.SignalWorkflow(callPermittedSignalName, request.RequestID) }, time.Second)
				}
			}).Once()
			if test.cancel {
				env.RegisterDelayedCallback(env.CancelWorkflow, time.Second)
			}
			var elapsed time.Duration
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				started := workflow.Now(ctx)
				err := RequirePermission(ctx, WaitForPermissionOptions{Identifier: "test", WorkflowID: "limiter"})
				elapsed = workflow.Now(ctx).Sub(started)
				return err
			})
			err := env.GetWorkflowError()
			if test.wantError == "" && err != nil {
				t.Fatal(err)
			}
			if test.wantError != "" && (err == nil || !strings.Contains(err.Error(), test.wantError)) {
				t.Fatalf("error = %v, want %q", err, test.wantError)
			}
			if elapsed != test.wantDuration {
				t.Errorf("wait = %s, want %s", elapsed, test.wantDuration)
			}
		})
	}
}

func TestRequirePermissionConcurrentCancellation(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var requests []waitForRateLimitSignal
	var cancelFirst workflow.CancelFunc
	env.OnSignalExternalWorkflow("default-test-namespace", "limiter", "", waitForRateLimitSignalName, mock.Anything).
		Return(nil).Run(func(args mock.Arguments) {
		request := args.Get(4).(waitForRateLimitSignal)
		env.RegisterDelayedCallback(func() {
			requests = append(requests, request)
			if len(requests) == 2 {
				env.RegisterDelayedCallback(func() {
					cancelFirst()
					env.SignalWorkflow(requests[0].CallbackSignalName, requests[0].RequestID)
				}, time.Second)
				env.RegisterDelayedCallback(func() {
					env.SignalWorkflow(requests[1].CallbackSignalName, requests[1].RequestID)
				}, 2*time.Second)
			}
		}, 0)
	}).Twice()
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		firstCtx, cancel := workflow.WithCancel(ctx)
		cancelFirst = cancel
		defer cancel()
		results := workflow.NewBufferedChannel(ctx, 2)
		workflow.Go(firstCtx, func(ctx workflow.Context) {
			err := RequirePermission(ctx, WaitForPermissionOptions{Identifier: "test", WorkflowID: "limiter"})
			if err == nil || !strings.Contains(err.Error(), "canceled") {
				t.Errorf("first wait = %v, want cancellation", err)
			}
			results.Send(ctx, struct{}{})
		})
		if err := workflow.Await(ctx, func() bool { return len(requests) == 1 }); err != nil {
			return err
		}
		workflow.Go(ctx, func(ctx workflow.Context) {
			if err := RequirePermission(ctx, WaitForPermissionOptions{Identifier: "test", WorkflowID: "limiter"}); err != nil {
				t.Errorf("second wait failed: %v", err)
			}
			results.Send(ctx, struct{}{})
		})
		for range 2 {
			results.Receive(ctx, nil)
		}
		return nil
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	env.AssertExpectations(t)
}

func TestRequirePermissionConcurrentReverseGrants(t *testing.T) {
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	var requests []waitForRateLimitSignal
	var completed [2]bool
	env.OnSignalExternalWorkflow("default-test-namespace", "limiter", "", waitForRateLimitSignalName, mock.Anything).
		Return(nil).Run(func(args mock.Arguments) {
		request := args.Get(4).(waitForRateLimitSignal)
		env.RegisterDelayedCallback(func() {
			requests = append(requests, request)
			if len(requests) == 2 {
				if requests[0].CallbackSignalName == "" || requests[0].CallbackSignalName == requests[1].CallbackSignalName {
					t.Error("concurrent requests must use distinct callback channels")
				}
				env.RegisterDelayedCallback(func() {
					env.SignalWorkflow(requests[1].CallbackSignalName, requests[1].RequestID)
				}, time.Second)
				env.RegisterDelayedCallback(func() {
					if completed[0] || !completed[1] {
						t.Errorf("completed before first grant = %v, want [false true]", completed)
					}
					env.SignalWorkflow(requests[0].CallbackSignalName, requests[0].RequestID)
				}, 2*time.Second)
			}
		}, 0)
	}).Twice()
	var elapsed time.Duration
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		started := workflow.Now(ctx)
		results := workflow.NewBufferedChannel(ctx, 2)
		for i := range 2 {
			workflow.Go(ctx, func(ctx workflow.Context) {
				err := RequirePermission(ctx, WaitForPermissionOptions{Identifier: "test", WorkflowID: "limiter"})
				completed[i] = err == nil
				results.Send(ctx, err)
			})
			if i == 0 {
				// Temporal invokes external-signal mocks on native goroutines, whose order is unspecified.
				if err := workflow.Await(ctx, func() bool { return len(requests) == 1 }); err != nil {
					return err
				}
			}
		}
		var errs []error
		for range 2 {
			var err error
			results.Receive(ctx, &err)
			errs = append(errs, err)
		}
		elapsed = workflow.Now(ctx).Sub(started)
		return errors.Join(errs...)
	})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	if completed != [2]bool{true, true} || elapsed != 2*time.Second {
		t.Fatalf("completed = %v, elapsed = %s; want both granted within two seconds", completed, elapsed)
	}
	env.AssertExpectations(t)
}
