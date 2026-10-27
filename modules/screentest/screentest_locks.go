// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// ConflictInfo represents information about a node conflict with another running screen test
type ConflictInfo struct {
	WorkflowID     string `json:"workflow_id"`
	RunID          string `json:"run_id"`
	EntrypointName string `json:"entrypoint_name"`
	StartTime      string `json:"start_time"`
	NodeListSyntax string `json:"node_list_syntax"`
	NodeCount      int    `json:"node_count"`
}

// CheckNodeConflicts queries the screentest_node_locks table to find any conflicts
// between the requested nodes and nodes currently locked by other running screen tests.
// The AcquireNodeLocks activity already cleans up locks from inactive workflows,
// so this table is the source of truth for which nodes are currently in use.
// It joins with screentest_runs to get entrypoint_name and created_at (start time)
// without needing to call Temporal.
func CheckNodeConflicts(
	ctx context.Context,
	pool *pgxpool.Pool,
	logger *slog.Logger,
	requestedNodes []string,
) ([]ConflictInfo, error) {
	if len(requestedNodes) == 0 {
		return []ConflictInfo{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	rows, err := pool.Query(ctx, `
		SELECT
			l.workflow_id,
			l.run_id,
			r.entrypoint_name,
			r.created_at,
			array_agg(l.hostname ORDER BY l.hostname) as nodes
		FROM screentest_node_locks l
		JOIN screentest_runs r ON l.tenant_uuid = r.tenant_uuid AND l.run_id = r.run_id
		WHERE l.tenant_uuid = @tenant_uuid
		  AND l.hostname = ANY(@requested_nodes)
		GROUP BY l.workflow_id, l.run_id, r.entrypoint_name, r.created_at
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "requested_nodes": requestedNodes})
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	conflicts := []ConflictInfo{}

	for rows.Next() {
		var workflowID, runID, entrypointName string
		var startTime time.Time
		var lockedNodes []string
		if err := rows.Scan(&workflowID, &runID, &entrypointName, &startTime, &lockedNodes); err != nil {
			logger.Error("Failed to scan node lock row - data integrity issue", "error", err)
			return nil, fmt.Errorf("failed to scan node lock row: %w", err)
		}

		sort.Strings(lockedNodes)

		conflicts = append(conflicts, ConflictInfo{
			WorkflowID:     workflowID,
			RunID:          runID,
			EntrypointName: entrypointName,
			StartTime:      startTime.Format(time.RFC3339),
			NodeListSyntax: slurmutil.ConvertToNodeListSyntax(lockedNodes),
			NodeCount:      len(lockedNodes),
		})
	}

	return conflicts, rows.Err()
}

// LockedNodeInfo is one node among the requested hostnames that is currently locked in screentest_node_locks.
type LockedNodeInfo struct {
	Hostname   string
	WorkflowID string
	RunID      string
	CreatedAt  time.Time
}

// dedupeStrings returns a sorted copy of s with duplicates removed. Input order is not preserved.
func dedupeStrings(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return slices.Compact(out)
}

// ListLockedNodesDB returns the locked nodes for the given requested nodes, with the locking workflow and lock row time.
func ListLockedNodesDB(
	ctx context.Context,
	pool *pgxpool.Pool,
	requestedNodes []string,
) ([]LockedNodeInfo, error) {
	requestedNodes = dedupeStrings(requestedNodes)
	if len(requestedNodes) == 0 {
		return []LockedNodeInfo{}, nil
	}

	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	rows, err := pool.Query(ctx, `
		SELECT hostname, workflow_id, run_id, created_at
		FROM screentest_node_locks
		WHERE tenant_uuid = @tenant_uuid
		  AND hostname = ANY(@requested_nodes)
		ORDER BY hostname
	`, pgx.NamedArgs{"tenant_uuid": tenantUUID, "requested_nodes": requestedNodes})
	if err != nil {
		return nil, fmt.Errorf("failed to query list of locked nodes for requested nodes %v: %w", requestedNodes, err)
	}
	defer rows.Close()

	var result []LockedNodeInfo
	for rows.Next() {
		var e LockedNodeInfo
		if err := rows.Scan(&e.Hostname, &e.WorkflowID, &e.RunID, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan locked node row: %w", err)
		}
		result = append(result, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// AcquireNodeLocksDB attempts to acquire locks for the given nodes.
// If the nodes are already locked, they will be added to the unavailableNodes list.
// If the nodes can be newly locked, they will be added to the lockedNodes list.
func AcquireNodeLocksDB(
	ctx context.Context,
	pool *pgxpool.Pool,
	logger *slog.Logger,
	workflowID string,
	runID string,
	nodes []string,
	bestEffort bool,
) (lockedNodes []string, unavailableNodes []string, err error) {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	query := "INSERT INTO screentest_node_locks (tenant_uuid, hostname, workflow_id, run_id) SELECT @tenant_uuid, UNNEST(@nodes::text[]), @workflow_id, @run_id"
	if bestEffort {
		query += " ON CONFLICT DO NOTHING RETURNING hostname"
	} else {
		query += " RETURNING hostname"
	}

	rows, err := pool.Query(ctx, query, pgx.NamedArgs{
		"tenant_uuid": tenantUUID,
		"nodes":       nodes,
		"workflow_id": workflowID,
		"run_id":      runID,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("failed to lock nodes: %w", err)
	}
	defer rows.Close()

	lockedNodesSet := make(map[string]bool)
	for rows.Next() {
		var hostname string
		if scanErr := rows.Scan(&hostname); scanErr != nil {
			return nil, nil, fmt.Errorf("failed to scan db results: %w", scanErr)
		}
		lockedNodesSet[hostname] = true
	}

	// Check for errors that occurred during iteration (e.g., constraint violations)
	if err = rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("failed to lock nodes: %w", err)
	}

	lockedNodes = []string{}
	unavailableNodes = []string{}
	for _, node := range nodes {
		if lockedNodesSet[node] {
			lockedNodes = append(lockedNodes, node)
		} else {
			unavailableNodes = append(unavailableNodes, node)
		}
	}

	logger.Info("Acquired node locks", "tenant_uuid", tenantUUID, "nodes_locked", len(lockedNodes), "nodes_unavailable", len(unavailableNodes))

	return lockedNodes, unavailableNodes, nil
}

// ReleaseNodeLocksDB releases the given run's locks for the given nodes. Scoping
// by run_id ensures a run only deletes its own locks: after a cancel/cleanup
// interleave the same hostname may already be re-held by a different run, and a
// hostname-only delete would remove that incumbent's lock.
func ReleaseNodeLocksDB(
	ctx context.Context,
	pool *pgxpool.Pool,
	logger *slog.Logger,
	runID string,
	nodes []string,
) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	tag, err := pool.Exec(ctx, "DELETE FROM screentest_node_locks WHERE tenant_uuid = @tenant_uuid AND run_id = @run_id AND hostname = ANY(@nodes)",
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID, "nodes": nodes})
	if err != nil {
		return fmt.Errorf("failed to delete node locks: %w", err)
	}
	logger.Info("Released node locks", "tenant_uuid", tenantUUID, "nodes_deleted", tag.RowsAffected())
	return nil
}

// RunWithLock represents a workflow run that has node locks
type RunWithLock struct {
	WorkflowID string
	RunID      string
}

// ClearInactiveNodeLocksDB clears any locks that are associated with a run that is no longer active.
// It queries all locks, checks their workflow status via Temporal, and deletes locks for inactive workflows.
// This is the database-level function that performs the cleanup operation.
func ClearInactiveNodeLocksDB(
	ctx context.Context,
	pool *pgxpool.Pool,
	temporalClient client.Client,
	logger *slog.Logger,
	metrics *ScreenTestMetrics,
) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)

	// Intentionally scoped to the calling tenant; in a multi-tenant deployment a scheduled workflow invokes this once per tenant.
	rows, err := pool.Query(ctx, "SELECT DISTINCT workflow_id, run_id FROM screentest_node_locks WHERE tenant_uuid = @tenant_uuid",
		pgx.NamedArgs{"tenant_uuid": tenantUUID})
	if err != nil {
		return err
	}
	defer rows.Close()

	runsWithLocks, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByName[RunWithLock])
	if err != nil {
		return fmt.Errorf("failed to scan run_ids: %w", err)
	}
	if rows.Err() != nil {
		return fmt.Errorf("row iteration error: %w", rows.Err())
	}

	var inactiveRunIds []string
	var failedDescribes []error
	for _, run := range runsWithLocks {
		description, describeErr := temporalClient.DescribeWorkflowExecution(ctx, run.WorkflowID, run.RunID)
		if describeErr != nil {
			var notFoundErr *serviceerror.NotFound
			if errors.As(describeErr, &notFoundErr) {
				// If the workflow execution does not exist, it may have been garbage-collected by Temporal
				inactiveRunIds = append(inactiveRunIds, run.RunID)
			} else {
				failedDescribes = append(failedDescribes, describeErr)
				logger.Error("failed to describe workflow execution", "tenant_uuid", tenantUUID, "error", describeErr, "workflow_id", run.WorkflowID, "run_id", run.RunID)
			}
			continue
		}

		switch description.WorkflowExecutionInfo.Status {
		case enums.WORKFLOW_EXECUTION_STATUS_RUNNING, enums.WORKFLOW_EXECUTION_STATUS_UNSPECIFIED:
			continue
		default:
			// all other statuses mean the run is no longer active
			inactiveRunIds = append(inactiveRunIds, run.RunID)
		}
	}

	if len(inactiveRunIds) > 0 {
		tag, err := pool.Exec(ctx, "DELETE FROM screentest_node_locks WHERE tenant_uuid = @tenant_uuid AND run_id = ANY(@inactive_run_ids)",
			pgx.NamedArgs{"tenant_uuid": tenantUUID, "inactive_run_ids": inactiveRunIds})
		if err != nil {
			return fmt.Errorf("failed to delete node locks: %w", err)
		}
		logger.Info("Cleared inactive node locks", "tenant_uuid", tenantUUID, "run_ids", inactiveRunIds)
		metrics.recordNodeLocksCleaned(tag.RowsAffected())
	}

	if len(failedDescribes) > 0 {
		// bubble up any failed temporal DescribeWorkflowExecution calls
		return errors.Join(failedDescribes...)
	}
	return nil
}
