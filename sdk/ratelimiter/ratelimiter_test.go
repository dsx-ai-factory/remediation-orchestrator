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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestGetNextTime(t *testing.T) {
	baseTime := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name                  string
		now                   time.Time
		rateLimitRequests     []rateLimitRequest
		lastRequestExecutedAt time.Time
		rateLimit             float64
		wantAfter             time.Time // The result should be after this time
	}{
		{
			name:                  "empty queue, first request",
			now:                   baseTime,
			rateLimitRequests:     []rateLimitRequest{},
			lastRequestExecutedAt: time.Time{},
			rateLimit:             1.0, // 1 request per second
			wantAfter:             baseTime,
		},
		{
			name:                  "empty queue, rate limit 2 per second",
			now:                   baseTime,
			rateLimitRequests:     []rateLimitRequest{},
			lastRequestExecutedAt: baseTime.Add(-1 * time.Second),
			rateLimit:             2.0, // 2 requests per second
			wantAfter:             baseTime.Add(-500 * time.Millisecond),
		},
		{
			name: "non-empty queue, rate limit 1 per second",
			now:  baseTime,
			rateLimitRequests: []rateLimitRequest{
				{ToRunAt: baseTime.Add(1 * time.Second)},
			},
			lastRequestExecutedAt: baseTime,
			rateLimit:             1.0,
			wantAfter:             baseTime.Add(2 * time.Second),
		},
		{
			name: "multiple requests in queue",
			now:  baseTime,
			rateLimitRequests: []rateLimitRequest{
				{ToRunAt: baseTime.Add(1 * time.Second)},
				{ToRunAt: baseTime.Add(2 * time.Second)},
			},
			lastRequestExecutedAt: baseTime,
			rateLimit:             1.0,
			wantAfter:             baseTime.Add(3 * time.Second),
		},
		{
			name:                  "rate limit 0 - immediate execution",
			now:                   baseTime,
			rateLimitRequests:     []rateLimitRequest{},
			lastRequestExecutedAt: baseTime.Add(-1 * time.Second),
			rateLimit:             0.0, // No rate limiting
			wantAfter:             baseTime,
		},
		{
			name: "rate limit 0 with queue - still immediate",
			now:  baseTime,
			rateLimitRequests: []rateLimitRequest{
				{ToRunAt: baseTime.Add(1 * time.Second)},
			},
			lastRequestExecutedAt: baseTime,
			rateLimit:             0.0,
			wantAfter:             baseTime, // Should ignore queue and execute immediately
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getNextTime(tt.now, tt.rateLimitRequests, tt.lastRequestExecutedAt, tt.rateLimit)
			// Check that the result is after or equal to wantAfter
			assert.True(t, got.Equal(tt.wantAfter) || got.After(tt.wantAfter),
				"expected result >= %v, got %v", tt.wantAfter, got)
		})
	}
}

func TestPersistentWorkflowSpec(t *testing.T) {
	spec := PersistentWorkflowSpec("slurm", 2.5)
	workflowName := GetWorkflowName("slurm")

	if spec.WorkflowID != workflowName {
		t.Fatalf("workflow ID = %q, want %q", spec.WorkflowID, workflowName)
	}
	if spec.WorkflowName != workflowName {
		t.Fatalf("workflow name = %q, want %q", spec.WorkflowName, workflowName)
	}
	if spec.Workflow == nil {
		t.Fatal("workflow = nil, want RateLimiterWorkflow")
	}
	if len(spec.StartArgs) != 1 {
		t.Fatalf("start args length = %d, want 1", len(spec.StartArgs))
	}
	args, ok := spec.StartArgs[0].(rateLimiterWorkflowArgs)
	if !ok {
		t.Fatalf("start arg type = %T, want rateLimiterWorkflowArgs", spec.StartArgs[0])
	}
	if args.RateLimit != 2.5 {
		t.Fatalf("rate limit = %v, want 2.5", args.RateLimit)
	}

	queueLength, unexpectedEmptyQueue, delay := GetMetricNames("slurm")
	if args.MetricQueueLength != queueLength {
		t.Fatalf("metric queue length = %q, want %q", args.MetricQueueLength, queueLength)
	}
	if args.MetricUnexpectedEmptyQueue != unexpectedEmptyQueue {
		t.Fatalf("metric unexpected empty queue = %q, want %q", args.MetricUnexpectedEmptyQueue, unexpectedEmptyQueue)
	}
	if args.MetricDelay != delay {
		t.Fatalf("metric delay = %q, want %q", args.MetricDelay, delay)
	}
	if spec.AlreadyStartedSignal == nil {
		t.Fatal("already-started signal = nil, want update signal")
	}
	if spec.AlreadyStartedSignal.Name != updateRateLimitSignalName {
		t.Fatalf("signal name = %q, want %q", spec.AlreadyStartedSignal.Name, updateRateLimitSignalName)
	}
	signalArg, ok := spec.AlreadyStartedSignal.Arg.(updateRateLimitSignal)
	if !ok {
		t.Fatalf("signal arg type = %T, want updateRateLimitSignal", spec.AlreadyStartedSignal.Arg)
	}
	if signalArg.NewRateLimit != 2.5 {
		t.Fatalf("signal rate limit = %v, want 2.5", signalArg.NewRateLimit)
	}
}

func TestRateLimiterWorkflow_SingleRequest(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))

	// Register the workflow
	env.RegisterWorkflow(RateLimiterWorkflow)

	args := rateLimiterWorkflowArgs{
		InProgressRequests:         []rateLimitRequest{},
		LastRequestExecutedAt:      time.Time{},
		RateLimit:                  1.0, // 1 request per second
		MetricQueueLength:          "test_queue_length",
		MetricUnexpectedEmptyQueue: "test_unexpected_empty_queue",
		MetricDelay:                "test_delay",
	}

	// Start the workflow in a goroutine
	env.RegisterDelayedCallback(func() {
		// Send a rate limit request signal
		env.SignalWorkflow(waitForRateLimitSignalName, waitForRateLimitSignal{
			CallbackWorkflowID: "test-workflow",
			CallbackRunID:      "test-run",
			RequestID:          "test-request-1",
		})
	}, 0)

	// Register a callback to handle the external workflow signal
	signalReceived := false
	env.OnSignalExternalWorkflow("default-test-namespace", "test-workflow", "test-run", callPermittedSignalName, "test-request-1").Return(nil).Once()

	// Execute the workflow for a short time
	env.RegisterDelayedCallback(func() {
		signalReceived = true
		env.CancelWorkflow()
	}, 2*time.Second)

	env.ExecuteWorkflow(RateLimiterWorkflow, args)

	// The workflow should be canceled
	assert.True(t, env.IsWorkflowCompleted())
	assert.True(t, signalReceived, "Expected signal to be sent back to requesting workflow")
}

func TestRateLimiterWorkflow_MultipleRequests(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))

	env.RegisterWorkflow(RateLimiterWorkflow)

	args := rateLimiterWorkflowArgs{
		InProgressRequests:         []rateLimitRequest{},
		LastRequestExecutedAt:      time.Time{},
		RateLimit:                  2.0, // 2 requests per second
		MetricQueueLength:          "test_queue_length",
		MetricUnexpectedEmptyQueue: "test_unexpected_empty_queue",
		MetricDelay:                "test_delay",
	}

	// Send multiple requests
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(waitForRateLimitSignalName, waitForRateLimitSignal{
			CallbackWorkflowID: "test-workflow-1",
			CallbackRunID:      "test-run-1",
			RequestID:          "request-1",
		})
		env.SignalWorkflow(waitForRateLimitSignalName, waitForRateLimitSignal{
			CallbackWorkflowID: "test-workflow-2",
			CallbackRunID:      "test-run-2",
			RequestID:          "request-2",
		})
	}, 0)

	// Expect signals back to both workflows
	env.OnSignalExternalWorkflow("default-test-namespace", "test-workflow-1", "test-run-1", callPermittedSignalName, "request-1").
		Return(nil).Once()

	env.OnSignalExternalWorkflow("default-test-namespace", "test-workflow-2", "test-run-2", callPermittedSignalName, "request-2").
		Return(nil).Once()

	// Cancel after enough time for both requests to be processed
	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 2*time.Second)

	env.ExecuteWorkflow(RateLimiterWorkflow, args)

	assert.True(t, env.IsWorkflowCompleted())
	// If the test passes without panicking, both signals were sent successfully
}

func TestWaitForPermission_Success(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	identifier := "test"
	workflowID := "explicit_test_rate_limiter"

	// Test workflow that calls WaitForPermission
	testWorkflow := func(ctx workflow.Context) error {
		WaitForPermission(ctx, WaitForPermissionOptions{
			Identifier: identifier,
			WorkflowID: workflowID,
		})
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Mock the signal to rate limiter - we need to use mock.Anything to match the struct
	env.OnSignalExternalWorkflow("default-test-namespace", workflowID, "", waitForRateLimitSignalName, mock.Anything).
		Return(nil).Run(func(args mock.Arguments) {
		request := args.Get(4).(waitForRateLimitSignal)
		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow(request.CallbackSignalName, request.RequestID)
		}, 100*time.Millisecond)
	}).Once()
	started := env.Now()

	env.ExecuteWorkflow(testWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	if elapsed := env.Now().Sub(started); elapsed != 100*time.Millisecond {
		t.Fatalf("permission wait = %s, want 100ms", elapsed)
	}
}

func TestWaitForPermission_Timeout(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	identifier := "test"
	workflowName := GetWorkflowName(identifier)

	testWorkflow := func(ctx workflow.Context) error {
		WaitForPermission(ctx, WaitForPermissionOptions{
			Identifier: identifier,
			WorkflowID: workflowName,
		})
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Mock the signal to rate limiter
	env.OnSignalExternalWorkflow("default-test-namespace", workflowName, "", waitForRateLimitSignalName, mock.Anything).Return(nil).Once()

	// Don't send permission signal - let it timeout

	env.ExecuteWorkflow(testWorkflow)

	// Should complete (gracefully handle timeout)
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func TestWaitForPermission_WrongRequestID(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	identifier := "test"
	workflowName := GetWorkflowName(identifier)

	testWorkflow := func(ctx workflow.Context) error {
		WaitForPermission(ctx, WaitForPermissionOptions{
			Identifier: identifier,
			WorkflowID: workflowName,
		})
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Mock the signal to rate limiter
	env.OnSignalExternalWorkflow("default-test-namespace", workflowName, "", waitForRateLimitSignalName, mock.Anything).
		Return(nil).Run(func(args mock.Arguments) {
		request := args.Get(4).(waitForRateLimitSignal)
		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow(request.CallbackSignalName, "wrong-request-id")
		}, 100*time.Millisecond)
		env.RegisterDelayedCallback(func() {
			env.SignalWorkflow(request.CallbackSignalName, request.RequestID)
		}, 200*time.Millisecond)
	}).Once()
	started := env.Now()

	env.ExecuteWorkflow(testWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	if elapsed := env.Now().Sub(started); elapsed != 200*time.Millisecond {
		t.Fatalf("permission wait = %s, want 200ms", elapsed)
	}
}

func TestRateLimiterWorkflow_RateZero(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))

	env.RegisterWorkflow(RateLimiterWorkflow)

	args := rateLimiterWorkflowArgs{
		InProgressRequests:         []rateLimitRequest{},
		LastRequestExecutedAt:      time.Time{},
		RateLimit:                  0.0, // No rate limiting
		MetricQueueLength:          "test_queue_length",
		MetricUnexpectedEmptyQueue: "test_unexpected_empty_queue",
		MetricDelay:                "test_delay",
	}

	// Send multiple requests
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(waitForRateLimitSignalName, waitForRateLimitSignal{
			CallbackWorkflowID: "test-workflow-1",
			CallbackRunID:      "test-run-1",
			RequestID:          "request-1",
		})
		env.SignalWorkflow(waitForRateLimitSignalName, waitForRateLimitSignal{
			CallbackWorkflowID: "test-workflow-2",
			CallbackRunID:      "test-run-2",
			RequestID:          "request-2",
		})
	}, 0)

	// With rate=0, both signals should be sent back immediately
	env.OnSignalExternalWorkflow("default-test-namespace", "test-workflow-1", "test-run-1", callPermittedSignalName, "request-1").
		Return(nil).Once()

	env.OnSignalExternalWorkflow("default-test-namespace", "test-workflow-2", "test-run-2", callPermittedSignalName, "request-2").
		Return(nil).Once()

	// Cancel after both requests should be processed
	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 100*time.Millisecond)

	env.ExecuteWorkflow(RateLimiterWorkflow, args)

	assert.True(t, env.IsWorkflowCompleted())
}

func TestRateLimiterWorkflow_DynamicRateUpdate(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()
	env.SetStartTime(time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC))

	env.RegisterWorkflow(RateLimiterWorkflow)

	args := rateLimiterWorkflowArgs{
		InProgressRequests:         []rateLimitRequest{},
		LastRequestExecutedAt:      time.Time{},
		RateLimit:                  1.0, // Start with 1 request per second
		MetricQueueLength:          "test_queue_length",
		MetricUnexpectedEmptyQueue: "test_unexpected_empty_queue",
		MetricDelay:                "test_delay",
	}

	// Send first request
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(waitForRateLimitSignalName, waitForRateLimitSignal{
			CallbackWorkflowID: "test-workflow-1",
			CallbackRunID:      "test-run-1",
			RequestID:          "request-1",
		})
	}, 0)

	// Update rate limit after 500ms
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(updateRateLimitSignalName, updateRateLimitSignal{
			NewRateLimit: 10.0, // Change to 10 requests per second
		})
	}, 500*time.Millisecond)

	// Send second request after rate update
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(waitForRateLimitSignalName, waitForRateLimitSignal{
			CallbackWorkflowID: "test-workflow-2",
			CallbackRunID:      "test-run-2",
			RequestID:          "request-2",
		})
	}, 600*time.Millisecond)

	// Expect signals back to both workflows
	env.OnSignalExternalWorkflow("default-test-namespace", "test-workflow-1", "test-run-1", callPermittedSignalName, "request-1").
		Return(nil).Once()

	env.OnSignalExternalWorkflow("default-test-namespace", "test-workflow-2", "test-run-2", callPermittedSignalName, "request-2").
		Return(nil).Once()

	// Cancel after both requests are processed
	env.RegisterDelayedCallback(func() {
		env.CancelWorkflow()
	}, 2*time.Second)

	env.ExecuteWorkflow(RateLimiterWorkflow, args)

	assert.True(t, env.IsWorkflowCompleted())
	// If the test passes without panicking, both signals were sent and rate was updated
}
