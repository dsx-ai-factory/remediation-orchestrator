// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
)

// PublishSharedResultStoreDispatch streams a complete 3.x dispatch document when
// shared result-store publishing is configured.
func (m *Module) PublishSharedResultStoreDispatch(ctx workflow.Context, document *scriptrt.File) error {
	if m.sharedResultStore == nil {
		return nil
	}
	return m.sharedResultStore.PublishDispatch(ctx, document)
}

// PublishSharedResultStoreRecord streams a complete 3.x decision record when
// shared result-store publishing is configured.
func (m *Module) PublishSharedResultStoreRecord(ctx workflow.Context, document *scriptrt.File) error {
	if m.sharedResultStore == nil {
		return nil
	}
	return m.sharedResultStore.PublishRecord(ctx, document)
}
