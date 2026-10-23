// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package temporaltest

import (
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

type TestWorker struct {
	ActivityEnv *testsuite.TestActivityEnvironment
	WorkflowEnv *testsuite.TestWorkflowEnvironment
}

func NewWorker() *TestWorker {
	ae := &testsuite.TestActivityEnvironment{}
	we := &testsuite.TestWorkflowEnvironment{}
	return &TestWorker{ActivityEnv: ae, WorkflowEnv: we}
}

func (tw *TestWorker) RegisterActivity(name string, act any) {
	tw.ActivityEnv.RegisterActivityWithOptions(act, activity.RegisterOptions{
		Name: name,
	})
}

func (tw *TestWorker) Run(<-chan any) error {
	return nil
}

func (tw *TestWorker) Start() (func(), error) {
	return func() {}, nil
}

func (tw *TestWorker) RegisterWorkflow(name string, wf any) {
	tw.WorkflowEnv.RegisterWorkflowWithOptions(wf, workflow.RegisterOptions{
		Name: name,
	})
}

func (tw *TestWorker) Stop() {}

func (tw *TestWorker) TaskQueue() string {
	return "default"
}
