// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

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
