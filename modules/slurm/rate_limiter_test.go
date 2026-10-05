// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package slurm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/ratelimiter"
)

// Tests for slurm-specific rate limiter integration
// The core rate limiter workflow tests are in internal/ratelimiter/ratelimiter_test.go
// These tests verify the slurm module's integration with the generic rate limiter

func waitForRateLimitPermission(ctx workflow.Context) {
	ratelimiter.WaitForPermission(ctx, ratelimiter.WaitForPermissionOptions{
		Identifier: slurmRateLimiterIdentifier,
		WorkflowID: ratelimiter.GetWorkflowName(slurmRateLimiterIdentifier),
	})
}

func TestWaitForRateLimitPermission_Success(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	// Test workflow that calls waitForRateLimitPermission
	testWorkflow := func(ctx workflow.Context) error {
		waitForRateLimitPermission(ctx)
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Mock the signal to rate limiter - we need to use mock.Anything to match the struct
	workflowName := ratelimiter.GetWorkflowName(slurmRateLimiterIdentifier)
	env.OnSignalExternalWorkflow("default-test-namespace", workflowName, "", "wait-for-rate-limit", mock.Anything).Return(nil).Once()

	// Simulate receiving permission signal
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow("call-permitted-by-rate-limiter", "test-request-id")
	}, 100*time.Millisecond)

	env.ExecuteWorkflow(testWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func TestWaitForRateLimitPermission_Timeout(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	testWorkflow := func(ctx workflow.Context) error {
		waitForRateLimitPermission(ctx)
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Mock the signal to rate limiter
	workflowName := ratelimiter.GetWorkflowName(slurmRateLimiterIdentifier)
	env.OnSignalExternalWorkflow("default-test-namespace", workflowName, "", "wait-for-rate-limit", mock.Anything).Return(nil).Once()

	// Don't send permission signal - let it timeout

	env.ExecuteWorkflow(testWorkflow)

	// Should complete (gracefully handle timeout)
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func TestWaitForRateLimitPermission_WrongRequestID(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	testWorkflow := func(ctx workflow.Context) error {
		waitForRateLimitPermission(ctx)
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Mock the signal to rate limiter
	workflowName := ratelimiter.GetWorkflowName(slurmRateLimiterIdentifier)
	env.OnSignalExternalWorkflow("default-test-namespace", workflowName, "", "wait-for-rate-limit", mock.Anything).Return(nil).Once()

	// Send wrong request ID first, then correct one
	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow("call-permitted-by-rate-limiter", "wrong-request-id")
	}, 100*time.Millisecond)

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow("call-permitted-by-rate-limiter", "correct-request-id")
	}, 200*time.Millisecond)

	env.ExecuteWorkflow(testWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func TestWaitForRateLimitPermission_SignalError(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	testWorkflow := func(ctx workflow.Context) error {
		waitForRateLimitPermission(ctx)
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Mock the signal to rate limiter to return an error
	workflowName := ratelimiter.GetWorkflowName(slurmRateLimiterIdentifier)
	env.OnSignalExternalWorkflow("default-test-namespace", workflowName, "", "wait-for-rate-limit", mock.Anything).
		Return(assert.AnError).Once()

	env.ExecuteWorkflow(testWorkflow)

	// Should complete gracefully even if signaling fails
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func TestWaitForRateLimitPermission_UsesCorrectWorkflowName(t *testing.T) {
	testSuite := &testsuite.WorkflowTestSuite{}
	env := testSuite.NewTestWorkflowEnvironment()

	testWorkflow := func(ctx workflow.Context) error {
		waitForRateLimitPermission(ctx)
		return nil
	}

	env.RegisterWorkflow(testWorkflow)

	// Verify it uses the slurm rate limiter workflow name
	env.OnSignalExternalWorkflow("default-test-namespace", "slurm_rate_limiter", "", "wait-for-rate-limit", mock.Anything).Return(nil).Once()

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow("call-permitted-by-rate-limiter", "test-request-id")
	}, 100*time.Millisecond)

	env.ExecuteWorkflow(testWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
}

func TestSlurmRateLimiterIdentifier(t *testing.T) {
	// Verify the slurm rate limiter uses the correct identifier
	assert.Equal(t, "slurm", slurmRateLimiterIdentifier)

	// Verify the workflow name is derived correctly
	workflowName := ratelimiter.GetWorkflowName(slurmRateLimiterIdentifier)
	assert.Equal(t, "slurm_rate_limiter", workflowName)

	// Verify metric names are derived correctly
	queueLength, unexpectedEmptyQueue, delay := ratelimiter.GetMetricNames(slurmRateLimiterIdentifier)
	assert.Equal(t, "maestro_slurm_rate_limiter_queue_length", queueLength)
	assert.Equal(t, "maestro_slurm_rate_limiter_unexpected_empty_queue", unexpectedEmptyQueue)
	assert.Equal(t, "slurm_rate_limiter_delay", delay)
}
