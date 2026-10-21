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
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// WorkflowTimeSeriesBucket is one time-bucket of workflow activity. Only
// workflows with a non-NULL workflow_name are counted; NULL-name runs are
// scheduled or canary jobs that skew operator-facing metrics.
//
// CompletedCount is status=COMPLETED only. OthersCount covers all other
// terminal statuses (FAILED, TERMINATED, CANCELED, TIMED_OUT, CONTINUED_AS_NEW).
// updated_at is the best available proxy for end time since the table has no
// explicit ended_at column.
type WorkflowTimeSeriesBucket struct {
	BucketStart    time.Time `db:"bucket_start"    json:"bucket_start"`
	StartedCount   int       `db:"started_count"   json:"started_count"`
	CompletedCount int       `db:"completed_count" json:"completed_count"`
	OthersCount    int       `db:"others_count"    json:"others_count"`
}

// workflowTimeSeriesQuery returns one row per bucket where at least one
// named workflow started or reached a terminal state. Buckets with no
// activity are omitted; the frontend renders them as gaps.
const workflowTimeSeriesQuery = `
    WITH started AS (
        SELECT floor(extract(epoch FROM started_at) / @bucket_seconds) * @bucket_seconds AS bucket_epoch,
               COUNT(*) AS started_count
        FROM script_workflow_runs
        WHERE started_at    >= @from
          AND started_at    <  @to
          AND tenant_uuid   =  @tenant_uuid
          AND workflow_name IS NOT NULL
        GROUP BY bucket_epoch
    ),
    terminal AS (
        SELECT floor(extract(epoch FROM updated_at) / @bucket_seconds) * @bucket_seconds AS bucket_epoch,
               COUNT(*) FILTER (WHERE status = 'COMPLETED')                                              AS completed_count,
               COUNT(*) FILTER (WHERE status IN ('FAILED', 'TERMINATED', 'CANCELED', 'TIMED_OUT', 'CONTINUED_AS_NEW')) AS others_count
        FROM script_workflow_runs
        WHERE status IN ('COMPLETED', 'FAILED', 'TERMINATED', 'CANCELED', 'TIMED_OUT', 'CONTINUED_AS_NEW')
          AND updated_at    >= @from
          AND updated_at    <  @to
          AND tenant_uuid   =  @tenant_uuid
          AND workflow_name IS NOT NULL
        GROUP BY bucket_epoch
    )
    SELECT
        to_timestamp(COALESCE(s.bucket_epoch, t.bucket_epoch)) AS bucket_start,
        COALESCE(s.started_count,   0)                         AS started_count,
        COALESCE(t.completed_count, 0)                         AS completed_count,
        COALESCE(t.others_count,    0)                         AS others_count
    FROM started s
    FULL OUTER JOIN terminal t ON s.bucket_epoch = t.bucket_epoch
    ORDER BY bucket_start
`

func (mod *Module) calculateWorkflowTimeSeries(
	ctx context.Context,
	from time.Time,
	to time.Time,
	bucketSize time.Duration,
) ([]WorkflowTimeSeriesBucket, error) {
	if bucketSize <= 0 {
		return nil, fmt.Errorf("bucketSize must be positive, got %v", bucketSize)
	}
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	rows, err := mod.pool.Query(ctx, workflowTimeSeriesQuery, pgx.NamedArgs{
		"from":           from,
		"to":             to,
		"bucket_seconds": bucketSize.Seconds(),
		"tenant_uuid":    tenantUUID,
	})
	if err != nil {
		return nil, fmt.Errorf("query workflow time series: %w", err)
	}
	buckets, err := pgx.CollectRows(rows, pgx.RowToStructByName[WorkflowTimeSeriesBucket])
	if err != nil {
		return nil, fmt.Errorf("collect workflow time series buckets: %w", err)
	}
	return buckets, nil
}
