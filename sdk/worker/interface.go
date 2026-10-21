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
