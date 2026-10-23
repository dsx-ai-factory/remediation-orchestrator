// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package worker

import "fmt"

type mockWorker struct{}

func NewMockWorker() Worker {
	return &mockWorker{}
}

func (m *mockWorker) RegisterWorkflow(workflowName string, wf any) {
	fmt.Printf("Registering workflow: %s\n", workflowName)
}

func (m *mockWorker) RegisterActivity(activityName string, act any) {
	fmt.Printf("Registering activity: %s\n", activityName)
}

func (m *mockWorker) RegisterDynamicActivity(act any) {
	fmt.Printf("Registering dynamic activity")
}

func (m *mockWorker) RegisterDynamicWorkflow(wf any) {
	fmt.Printf("Registering dynamic workflow")
}

func (m *mockWorker) Run(<-chan any) error {
	return nil
}

func (m *mockWorker) Start() (func(), error) {
	return func() {}, nil
}

func (m *mockWorker) Stop() {
}

func (m *mockWorker) TaskQueue() string {
	return "mock-task-queue"
}
