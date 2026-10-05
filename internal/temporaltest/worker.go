// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
