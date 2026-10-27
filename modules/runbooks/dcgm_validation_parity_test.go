// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package runbooks

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/command"
)

type activityBackedDCGMExecutor struct {
	calls []command.ExecuteCommandArgs
}

func (executor *activityBackedDCGMExecutor) ExecuteCommand(ctx workflow.Context, args command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	if reflect.DeepEqual(args, dcgmRuntimePreflightCommandArgs("fake-node")) {
		return &command.ExecuteCommandResult{}, nil
	}
	executor.calls = append(executor.calls, args)
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 24 * time.Hour})
	var result *command.ExecuteCommandResult
	if err := workflow.ExecuteActivity(ctx, dcgmTestCommandActivity, args).Get(ctx, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (*activityBackedDCGMExecutor) WaitForResponse(workflow.Context, command.WaitForResponseArgs) (*command.WaitForResponseResult, error) {
	return nil, errors.New("unexpected WaitForResponse call")
}

func dcgmTestCommandActivity(context.Context, command.ExecuteCommandArgs) (*command.ExecuteCommandResult, error) {
	return nil, errors.New("dcgmTestCommandActivity must be mocked")
}

func TestDCGMValidationDirectSharesDeadlineWithinOuterGroup(t *testing.T) {
	t.Parallel()

	const pass = `{"DCGM Diagnostic":{"test_categories":[{"category":"Fake deployment","tests":[]},{"category":"Fake integration","tests":[]}]}}`
	executor := &activityBackedDCGMExecutor{}
	got, elapsed, err := executeDCGMWorkflowTest(t, directDCGMTestModule(executor), &ClusterConfig{}, func(env *testsuite.TestWorkflowEnvironment) {
		env.OnActivity(dcgmTestCommandActivity, mock.Anything, mock.Anything).
			After(time.Minute).
			Return(&command.ExecuteCommandResult{}, nil).
			Once()
		env.OnActivity(dcgmTestCommandActivity, mock.Anything, mock.Anything).
			Return(&command.ExecuteCommandResult{Stdout: pass}, nil).
			Once()
	})
	if err != nil {
		t.Fatalf("dcgmValidationImpl() error = %v", err)
	}
	if got.Results.Result != "PASS" || elapsed != 90*time.Second {
		t.Fatalf("result/elapsed = %#v/%v, want PASS/1m30s", got.Results, elapsed)
	}
	wantTimeouts := []time.Duration{179 * time.Minute, 177*time.Minute + 30*time.Second}
	for index, want := range wantTimeouts {
		if executor.calls[index].Timeout != want {
			t.Errorf("call %d timeout = %v, want remaining group budget %v", index, executor.calls[index].Timeout, want)
		}
	}
}

func TestDCGMValidationDirectGroupDeadlineExhaustionIsTypedTimeout(t *testing.T) {
	t.Parallel()

	executor := &activityBackedDCGMExecutor{}
	got, elapsed, err := executeDCGMWorkflowTest(t, directDCGMTestModule(executor), &ClusterConfig{}, func(env *testsuite.TestWorkflowEnvironment) {
		for range 3 {
			env.OnActivity(dcgmTestCommandActivity, mock.Anything, mock.Anything).
				After(178*time.Minute+50*time.Second).
				Return(&command.ExecuteCommandResult{}, nil).
				Once()
		}
	})
	if err == nil || got != nil {
		t.Fatalf("result/error = %#v/%v, want typed timeout", got, err)
	}
	if !temporal.IsTimeoutError(err) {
		t.Fatalf("error = %T %v, want Temporal timeout", err, err)
	}
	if len(executor.calls) != 3 || elapsed != 9*time.Hour+42*time.Minute {
		t.Fatalf("calls/elapsed = %d/%v, want 3/9h42m", len(executor.calls), elapsed)
	}
	for index, call := range executor.calls {
		if call.Timeout != dcgmExecutionGroupTimeout {
			t.Errorf("call %d timeout = %v, want 179m", index, call.Timeout)
		}
	}
}

func TestDCGMValidationDirectAttemptsComeFromTerminalOuterGroup(t *testing.T) {
	t.Parallel()

	const pass = `{"DCGM Diagnostic":{"test_categories":[{"category":"Fake deployment","tests":[]},{"category":"Fake integration","tests":[]}]}}`
	executor := &recordingDCGMExecutor{responses: []dcgmCommandResponse{
		{result: &command.ExecuteCommandResult{}},
		{err: errors.New("synthetic transport failure")},
		{result: &command.ExecuteCommandResult{Stdout: pass}},
	}}
	got, _, err := executeDCGMWorkflowTest(t, directDCGMTestModule(executor), &ClusterConfig{}, nil)
	if err != nil {
		t.Fatalf("dcgmValidationImpl() error = %v", err)
	}
	if len(got.Results.Attempts) != 1 || got.Results.Attempts[0].Attempt != 0 || got.Results.Attempts[0].Result != "PASS" {
		t.Fatalf("terminal attempts = %#v, want only later-group PASS attempt zero", got.Results.Attempts)
	}
}
