// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package workertest

import (
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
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
