// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalutil

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/workflow"
)

type recordingClient struct {
	client.Client

	executeErr error
	signalErr  error

	startOptions client.StartWorkflowOptions
	workflow     any
	args         []any

	signalWorkflowID string
	signalRunID      string
	signalName       string
	signalArg        any
}

func (c *recordingClient) ExecuteWorkflow(
	_ context.Context,
	options client.StartWorkflowOptions,
	wf any,
	args ...any,
) (client.WorkflowRun, error) {
	c.startOptions = options
	c.workflow = wf
	c.args = args
	return nil, c.executeErr
}

func (c *recordingClient) SignalWorkflow(
	_ context.Context,
	workflowID string,
	runID string,
	signalName string,
	arg any,
) error {
	c.signalWorkflowID = workflowID
	c.signalRunID = runID
	c.signalName = signalName
	c.signalArg = arg
	return c.signalErr
}

func TestStartOrSignalPersistentWorkflowStartsWorkflow(t *testing.T) {
	tc := &recordingClient{}
	spec := PersistentWorkflowSpec{
		WorkflowID:   "test-workflow-id",
		WorkflowName: "test-workflow-name",
		Workflow:     func(workflow.Context) error { return nil },
		StartArgs:    []any{"start-arg"},
	}

	if err := StartOrSignalGlobalPersistentWorkflow(t.Context(), tc, "test-task-queue", spec); err != nil {
		t.Fatalf("StartOrSignalGlobalPersistentWorkflow returned error: %v", err)
	}

	if tc.startOptions.ID != spec.WorkflowID {
		t.Fatalf("workflow ID = %q, want %q", tc.startOptions.ID, spec.WorkflowID)
	}
	if tc.startOptions.TaskQueue != "test-task-queue" {
		t.Fatalf("task queue = %q, want %q", tc.startOptions.TaskQueue, "test-task-queue")
	}
	if !tc.startOptions.WorkflowExecutionErrorWhenAlreadyStarted {
		t.Fatal("WorkflowExecutionErrorWhenAlreadyStarted = false, want true")
	}
	if tc.workflow != spec.WorkflowName {
		t.Fatalf("started workflow = %v, want %q", tc.workflow, spec.WorkflowName)
	}
	if len(tc.args) != 1 || tc.args[0] != "start-arg" {
		t.Fatalf("start args = %v, want [start-arg]", tc.args)
	}
	if tc.signalName != "" {
		t.Fatalf("unexpected signal %q", tc.signalName)
	}
}

func TestStartOrSignalPersistentWorkflowSignalsExistingWorkflow(t *testing.T) {
	tc := &recordingClient{
		executeErr: serviceerror.NewWorkflowExecutionAlreadyStarted("already running", "", "run-id"),
	}
	spec := PersistentWorkflowSpec{
		WorkflowID:   "test-workflow-id",
		WorkflowName: "test-workflow-name",
		Workflow:     func(workflow.Context) error { return nil },
		AlreadyStartedSignal: &PersistentWorkflowSignal{
			Name: "update",
			Arg:  "payload",
		},
	}

	if err := StartOrSignalGlobalPersistentWorkflow(t.Context(), tc, "test-task-queue", spec); err != nil {
		t.Fatalf("StartOrSignalGlobalPersistentWorkflow returned error: %v", err)
	}

	if tc.signalWorkflowID != spec.WorkflowID {
		t.Fatalf("signal workflow ID = %q, want %q", tc.signalWorkflowID, spec.WorkflowID)
	}
	if tc.signalRunID != "" {
		t.Fatalf("signal run ID = %q, want empty", tc.signalRunID)
	}
	if tc.signalName != spec.AlreadyStartedSignal.Name {
		t.Fatalf("signal name = %q, want %q", tc.signalName, spec.AlreadyStartedSignal.Name)
	}
	if tc.signalArg != spec.AlreadyStartedSignal.Arg {
		t.Fatalf("signal arg = %v, want %v", tc.signalArg, spec.AlreadyStartedSignal.Arg)
	}
}

func TestStartOrSignalPersistentWorkflowExistingWorkflowWithoutSignal(t *testing.T) {
	tc := &recordingClient{
		executeErr: serviceerror.NewWorkflowExecutionAlreadyStarted("already running", "", "run-id"),
	}
	spec := PersistentWorkflowSpec{
		WorkflowID:   "test-workflow-id",
		WorkflowName: "test-workflow-name",
		Workflow:     func(workflow.Context) error { return nil },
	}

	if err := StartOrSignalGlobalPersistentWorkflow(t.Context(), tc, "test-task-queue", spec); err != nil {
		t.Fatalf("StartOrSignalGlobalPersistentWorkflow returned error: %v", err)
	}
	if tc.signalName != "" {
		t.Fatalf("unexpected signal %q", tc.signalName)
	}
}

func TestStartOrSignalPersistentWorkflowWrapsStartError(t *testing.T) {
	tc := &recordingClient{executeErr: errors.New("start failed")}
	spec := PersistentWorkflowSpec{
		WorkflowID:   "test-workflow-id",
		WorkflowName: "test-workflow-name",
		Workflow:     func(workflow.Context) error { return nil },
	}

	err := StartOrSignalGlobalPersistentWorkflow(t.Context(), tc, "test-task-queue", spec)
	if err == nil {
		t.Fatal("expected StartOrSignalPersistentWorkflow to return error")
	}
	if !strings.Contains(err.Error(), "failed to start persistent workflow test-workflow-id") {
		t.Fatalf("error = %q, want workflow ID context", err.Error())
	}
}

func TestStartOrSignalPersistentWorkflowWrapsSignalError(t *testing.T) {
	tc := &recordingClient{
		executeErr: serviceerror.NewWorkflowExecutionAlreadyStarted("already running", "", "run-id"),
		signalErr:  errors.New("signal failed"),
	}
	spec := PersistentWorkflowSpec{
		WorkflowID:   "test-workflow-id",
		WorkflowName: "test-workflow-name",
		Workflow:     func(workflow.Context) error { return nil },
		AlreadyStartedSignal: &PersistentWorkflowSignal{
			Name: "update",
			Arg:  "payload",
		},
	}

	err := StartOrSignalGlobalPersistentWorkflow(t.Context(), tc, "test-task-queue", spec)
	if err == nil {
		t.Fatal("expected StartOrSignalPersistentWorkflow to return error")
	}
	if !strings.Contains(err.Error(), "failed to signal running persistent workflow test-workflow-id") {
		t.Fatalf("error = %q, want workflow ID context", err.Error())
	}
}
