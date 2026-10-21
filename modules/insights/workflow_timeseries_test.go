// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: LicenseRef-NvidiaProprietary
//
// NVIDIA CORPORATION, its affiliates and licensors retain all intellectual
// property and proprietary rights in and to this material, related
// documentation and any modifications thereto. Any use, reproduction,
// disclosure or distribution of this material and related documentation
// without an express license agreement from NVIDIA CORPORATION or
// its affiliates is strictly prohibited.

package insights

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

// insertWorkflowRunAt inserts a workflow run with explicit timestamps.
// workflowName may be nil to simulate runs without a registered name.
func insertWorkflowRunAt(ctx context.Context, t *testing.T, pool *pgxpool.Pool, workflowID, status string, startedAt, updatedAt time.Time, workflowName *string) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO script_workflow_runs
			(workflow_id, run_id, script_name, script_sha256, started_at, updated_at, status, indexed_by_version, tenant_uuid, workflow_name)
		VALUES
			($1, $2, 'breakfix.star', '', $3, $4, $5, 1, '00000000-0000-0000-0000-000000000001', $6)
	`, workflowID, workflowID+"-run", startedAt, updatedAt, status, workflowName)
	if err != nil {
		t.Fatalf("insertWorkflowRunAt: %v", err)
	}
}

func named(s string) *string { return &s }

func TestCalculateWorkflowTimeSeries(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	hour := time.Hour

	tests := []struct {
		name       string
		setup      func(ctx context.Context, t *testing.T, pool *pgxpool.Pool)
		from       time.Time
		to         time.Time
		bucketSize time.Duration
		want       []WorkflowTimeSeriesBucket
	}{
		{
			name:       "empty table returns empty slice",
			setup:      func(_ context.Context, _ *testing.T, _ *pgxpool.Pool) {},
			from:       t0,
			to:         t0.Add(24 * hour),
			bucketSize: hour,
			want:       []WorkflowTimeSeriesBucket{},
		},
		{
			name: "started runs bucketed by started_at",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				wn := named("break_fix")
				insertWorkflowRunAt(ctx, t, pool, "wf-1", "RUNNING", t0.Add(30*time.Minute), t0.Add(30*time.Minute), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-2", "RUNNING", t0.Add(45*time.Minute), t0.Add(45*time.Minute), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-3", "RUNNING", t0.Add(90*time.Minute), t0.Add(90*time.Minute), wn)
			},
			from:       t0,
			to:         t0.Add(3 * hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, StartedCount: 2},
				{BucketStart: t0.Add(hour), StartedCount: 1},
			},
		},
		{
			name: "COMPLETED status goes to completed_count, not others_count",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				wn := named("break_fix")
				insertWorkflowRunAt(ctx, t, pool, "wf-done", "COMPLETED", t0.Add(-2*hour), t0.Add(30*time.Minute), wn)
			},
			from:       t0,
			to:         t0.Add(hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, CompletedCount: 1},
			},
		},
		{
			name: "non-COMPLETED terminal statuses go to others_count",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				wn := named("break_fix")
				for i, status := range []string{"FAILED", "TERMINATED", "CANCELED", "TIMED_OUT", "CONTINUED_AS_NEW"} {
					insertWorkflowRunAt(ctx, t, pool, "wf-"+status, status,
						t0.Add(-hour),
						t0.Add(time.Duration(i)*10*time.Minute), wn)
				}
			},
			from:       t0,
			to:         t0.Add(hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, OthersCount: 5},
			},
		},
		{
			name: "completed and others split correctly in same bucket",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				wn := named("break_fix")
				insertWorkflowRunAt(ctx, t, pool, "wf-comp", "COMPLETED", t0.Add(-hour), t0.Add(10*time.Minute), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-fail", "FAILED", t0.Add(-hour), t0.Add(20*time.Minute), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-term", "TERMINATED", t0.Add(-hour), t0.Add(30*time.Minute), wn)
			},
			from:       t0,
			to:         t0.Add(hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, CompletedCount: 1, OthersCount: 2},
			},
		},
		{
			name: "runs with null workflow_name are excluded",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				insertWorkflowRunAt(ctx, t, pool, "wf-named", "RUNNING", t0.Add(10*time.Minute), t0.Add(10*time.Minute), named("break_fix"))
				insertWorkflowRunAt(ctx, t, pool, "wf-null", "RUNNING", t0.Add(20*time.Minute), t0.Add(20*time.Minute), nil)
			},
			from:       t0,
			to:         t0.Add(hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, StartedCount: 1},
			},
		},
		{
			name: "running status does not appear in completed or others",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				wn := named("break_fix")
				insertWorkflowRunAt(ctx, t, pool, "wf-run", "RUNNING", t0.Add(10*time.Minute), t0.Add(10*time.Minute), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-done", "COMPLETED", t0.Add(-hour), t0.Add(20*time.Minute), wn)
			},
			from:       t0,
			to:         t0.Add(hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, StartedCount: 1, CompletedCount: 1},
			},
		},
		{
			name: "runs started outside window are excluded from started count",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				wn := named("break_fix")
				insertWorkflowRunAt(ctx, t, pool, "wf-before", "RUNNING", t0.Add(-10*time.Minute), t0.Add(-10*time.Minute), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-after", "RUNNING", t0.Add(2*hour), t0.Add(2*hour), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-in", "RUNNING", t0.Add(30*time.Minute), t0.Add(30*time.Minute), wn)
			},
			from:       t0,
			to:         t0.Add(hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, StartedCount: 1},
			},
		},
		{
			name: "bucket with only completions and bucket with only starts",
			setup: func(ctx context.Context, t *testing.T, pool *pgxpool.Pool) {
				wn := named("break_fix")
				insertWorkflowRunAt(ctx, t, pool, "wf-start", "RUNNING", t0.Add(10*time.Minute), t0.Add(10*time.Minute), wn)
				insertWorkflowRunAt(ctx, t, pool, "wf-comp", "COMPLETED", t0.Add(-hour), t0.Add(90*time.Minute), wn)
			},
			from:       t0,
			to:         t0.Add(3 * hour),
			bucketSize: hour,
			want: []WorkflowTimeSeriesBucket{
				{BucketStart: t0, StartedCount: 1},
				{BucketStart: t0.Add(hour), CompletedCount: 1},
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			pool := dbtest.NewMaestroTestDB(t)
			tt.setup(ctx, t, pool)

			mod := &Module{pool: pool, logger: slogt.New(t)}
			got, err := mod.calculateWorkflowTimeSeries(ctx, tt.from, tt.to, tt.bucketSize)
			if err != nil {
				t.Fatalf("calculateWorkflowTimeSeries() error = %v", err)
			}

			if len(got) != len(tt.want) {
				t.Fatalf("got %d buckets, want %d: %+v", len(got), len(tt.want), got)
			}
			for i, w := range tt.want {
				if !got[i].BucketStart.Equal(w.BucketStart) {
					t.Errorf("bucket[%d].BucketStart = %v, want %v", i, got[i].BucketStart, w.BucketStart)
				}
				if got[i].StartedCount != w.StartedCount {
					t.Errorf("bucket[%d].StartedCount = %d, want %d", i, got[i].StartedCount, w.StartedCount)
				}
				if got[i].CompletedCount != w.CompletedCount {
					t.Errorf("bucket[%d].CompletedCount = %d, want %d", i, got[i].CompletedCount, w.CompletedCount)
				}
				if got[i].OthersCount != w.OthersCount {
					t.Errorf("bucket[%d].OthersCount = %d, want %d", i, got[i].OthersCount, w.OthersCount)
				}
			}
		})
	}
}
