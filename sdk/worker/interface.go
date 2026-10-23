// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package worker

// Worker provides an interface for registering workflows.
type Worker interface {
	// RegisterWorkflow registers a workflow with the worker.
	RegisterWorkflow(workflowName string, wf any)

	// RegisterActivity registers an activity with the worker.
	RegisterActivity(activityName string, act any)

	// RegisterDynamicActivity registers a dynamic activity with the worker.
	RegisterDynamicActivity(act any)

	// RegisterDynamicWorkflow registers a dynamic workflow with the worker.
	RegisterDynamicWorkflow(wf any)

	// Run blocks until interrupted or a fatal error occurs. Signal shutdown through
	// interruptCh rather than calling Stop, which can race with startup.
	Run(interruptCh <-chan any) error

	// Start starts the worker.
	Start() (func(), error)

	// Stop stops the worker.
	Stop()

	// TaskQueue returns the task queue of the worker.
	TaskQueue() string
}
