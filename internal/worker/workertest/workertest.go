// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package workertest

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/internal/worker"
)

// RecordingWorker wraps a mock Worker and records the names of every activity
// and workflow registered against it. Tests use it to assert registration
// behavior without needing a live Temporal worker.
type RecordingWorker struct {
	worker.Worker
	Activities map[string]any
	Workflows  map[string]any
}

func NewRecordingWorker() *RecordingWorker {
	return &RecordingWorker{
		Worker:     worker.NewMockWorker(),
		Activities: map[string]any{},
		Workflows:  map[string]any{},
	}
}

func (w *RecordingWorker) RegisterActivity(name string, fn any) {
	w.Activities[name] = fn
}

func (w *RecordingWorker) RegisterWorkflow(name string, fn any) {
	w.Workflows[name] = fn
}
