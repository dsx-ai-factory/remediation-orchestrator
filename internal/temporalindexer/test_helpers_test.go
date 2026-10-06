// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package temporalindexer

import (
	"context"
	"time"

	"github.com/dsx-ai-factory/remediation-orchestrator/internal/indexer"
)

func insertTestTemporalRun(ctx context.Context, ts *TemporalStore, run *indexer.IndexerRun) error {
	if err := ts.mainStore.InsertTemporalWorkflowRun(ctx, run.WorkflowID, run.RunID, run.WorkflowType, run.StartedAt, nil, nil); err != nil {
		return err
	}
	_, err := ts.GetIndexerRun(ctx, run.WorkflowID, run.RunID)
	if err != nil {
		return err
	}
	if run.Status != "RUNNING" || run.CompletedAt != nil || run.LastAnalyzedAt != nil || run.IndexedByVersion != 0 || run.IndexingError != nil || run.IndexingRetries != 0 {
		err = ts.UpdateRun(ctx, run.WorkflowID, run.RunID, &indexer.IndexerRunUpdate{
			Status:           run.Status,
			CompletedAt:      run.CompletedAt,
			LastAnalyzedAt:   run.LastAnalyzedAt,
			IndexedByVersion: run.IndexedByVersion,
			IndexingError:    run.IndexingError,
			IndexingRetries:  run.IndexingRetries,
		})
		if err != nil {
			return err
		}
	}
	return err
}

func timePtr(t time.Time) *time.Time {
	return &t
}

func stringPtr(s string) *string {
	return &s
}
