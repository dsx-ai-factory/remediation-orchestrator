// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package screentest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/temporal"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/slurm/slurmutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// ManualOverrideTag marks history rows and runs touched by a manual override so
// they are distinguishable in history and the runs list.
const ManualOverrideTag = "manual_override"

// Event-level tag keys carrying override provenance on each screentest_history row.
const (
	overrideCreatedByTagKey = "created_by"
	overrideReasonTagKey    = "reason"
)

// OverrideRunArgs is the activity input. Nodes is raw SLURM node-list syntax (empty
// = every overridable node); Result is the target terminal event type.
type OverrideRunArgs struct {
	RunID  string
	Reason string
	Nodes  string
	Result string
}

// OverrideRunResult reports which nodes were flipped.
type OverrideRunResult struct {
	NodesOverridden int
	Hostnames       []string
}

// expandNodeList expands a SLURM node list expression (e.g. "node[001-003]") into
// concrete hostnames.
func expandNodeList(expr string) ([]string, error) {
	seq, err := slurmutil.EnumerateNodeList(expr)
	if err != nil {
		return nil, err
	}
	var hostnames []string
	for h := range seq {
		hostnames = append(hostnames, h)
	}
	return hostnames, nil
}

type overrideActivities struct {
	pool *pgxpool.Pool
}

func newOverrideActivities(pool *pgxpool.Pool) *overrideActivities {
	return &overrideActivities{pool: pool}
}

// OverrideRun appends a marked terminal event per overridable node into the target
// run's own orchestration, flipping only nodes whose latest result differs from
// Result. createdBy comes from the caller identity (the REPL operator).
func (a *overrideActivities) OverrideRun(ctx context.Context, args OverrideRunArgs) (*OverrideRunResult, error) {
	if args.RunID == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"override_run requires a run_id", "InvalidArgument", nil)
	}
	if strings.TrimSpace(args.Reason) == "" {
		return nil, temporal.NewNonRetryableApplicationError(
			"override_run requires a non-empty reason", "InvalidArgument", nil)
	}
	target := history.EventType(args.Result)
	if target != history.EventTypePassed && target != history.EventTypeFailed {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("result must be PASSED or FAILED, got %q", args.Result), "InvalidArgument", nil)
	}

	createdBy := identity.FromContext(ctx).ActorID

	tx, err := a.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to begin override tx: %w", err)
	}
	defer tx.Rollback(ctx)

	// Confirm the run exists for an error distinct from "no node results".
	if _, runErr := GetScreenTestRun(ctx, tx, args.RunID); runErr != nil {
		// A genuinely missing run is permanent; a query/scan failure is transient
		// and must stay retryable.
		if errors.Is(runErr, pgx.ErrNoRows) {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("run %q not found", args.RunID), "NotFound", runErr)
		}
		return nil, fmt.Errorf("failed to load run %q: %w", args.RunID, runErr)
	}

	latest, err := history.GetLatestHistoryEventsByRun(ctx, tx, args.RunID)
	if err != nil {
		return nil, err
	}
	if len(latest) == 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("run %q has no recorded node results to override", args.RunID), "NotFound", nil)
	}

	// Overridable = nodes whose latest result differs from the target.
	overridable := make(map[string]*history.ScreenTestHistory)
	for hostname, ev := range latest {
		if ev.EventType != target {
			overridable[hostname] = ev
		}
	}

	// Optional subset narrowing. A requested node absent from the run is a real
	// error, but one already at the target is a no-op we silently drop: that keeps
	// the activity idempotent so a Temporal retry after a committed override (which
	// re-reads the now-overridden rows as latest) does not fail an applied change.
	if args.Nodes != "" {
		requested, err := expandNodeList(args.Nodes)
		if err != nil {
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("invalid nodes %q", args.Nodes), "InvalidArgument", err)
		}
		subset := make(map[string]*history.ScreenTestHistory, len(requested))
		var unknown []string
		for _, h := range requested {
			if _, inRun := latest[h]; !inRun {
				unknown = append(unknown, h)
				continue
			}
			if ev, ok := overridable[h]; ok {
				subset[h] = ev
			}
		}
		if len(unknown) > 0 {
			sort.Strings(unknown)
			return nil, temporal.NewNonRetryableApplicationError(
				fmt.Sprintf("nodes not in run %q: %v", args.RunID, unknown), "InvalidArgument", nil)
		}
		overridable = subset
	}

	// Every selected node is already at the target, so there is nothing to write.
	// Return success rather than erroring: the override either never needed to run
	// or already applied (see the idempotency note above).
	if len(overridable) == 0 {
		return &OverrideRunResult{NodesOverridden: 0, Hostnames: []string{}}, nil
	}

	hostnames := make([]string, 0, len(overridable))
	for h := range overridable {
		hostnames = append(hostnames, h)
	}
	sort.Strings(hostnames)

	// Every override event must carry a datacenter_node_id: get_status matches on
	// it, so an event without one would be written yet invisible to the pipeline —
	// a silent no-op that still reports success. Real terminal events always have a
	// DCN, so a missing one signals unresolved node identity; fail loudly.
	var missingDCN []string
	for _, hostname := range hostnames {
		if src := overridable[hostname]; src.DatacenterNodeID == nil || *src.DatacenterNodeID == "" {
			missingDCN = append(missingDCN, hostname)
		}
	}
	if len(missingDCN) > 0 {
		return nil, temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("run %q has overridable nodes with no datacenter_node_id (cannot be made visible to get_status): %v", args.RunID, missingDCN),
			"FailedPrecondition", nil)
	}

	occurredAt := time.Now().UTC()
	tags := map[string]string{
		ManualOverrideTag:       "true",
		overrideCreatedByTagKey: createdBy,
		overrideReasonTagKey:    args.Reason,
	}

	for _, hostname := range hostnames {
		src := overridable[hostname]
		hn := hostname
		rec := &history.ScreenTestHistory{
			OccurredAt:       occurredAt,
			OrchestrationID:  src.OrchestrationID,
			PhaseNumber:      src.PhaseNumber,
			PhaseName:        src.PhaseName,
			GroupID:          src.GroupID,
			Hostname:         &hn,
			DatacenterNodeID: src.DatacenterNodeID,
			TestKind:         src.TestKind,
			EventType:        target,
			WorkflowID:       src.WorkflowID,
			RunID:            args.RunID,
			Tags:             tags,
		}
		if err := history.Insert(ctx, tx, rec); err != nil {
			return nil, fmt.Errorf("failed to insert override event for %s: %w", hostname, err)
		}
	}

	if err := stampRunOverrideTag(ctx, tx, args.RunID); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit override: %w", err)
	}

	return &OverrideRunResult{NodesOverridden: len(hostnames), Hostnames: hostnames}, nil
}

// stampRunOverrideTag idempotently attaches ManualOverrideTag to the run so the
// runs list flags it.
func stampRunOverrideTag(ctx context.Context, tx pgx.Tx, runID string) error {
	tenantUUID := tenantcontext.ResolveUUIDFromContextWithDefault(ctx, tenant.DefaultTenantUUID)
	if _, err := tx.Exec(ctx, `
		INSERT INTO screentest_tags (tenant_uuid, value)
		VALUES (@tenant_uuid, @value)
		ON CONFLICT (tenant_uuid, value) DO NOTHING`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "value": ManualOverrideTag}); err != nil {
		return fmt.Errorf("failed to upsert override tag: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO screentest_run_tag (tenant_uuid, run_id, tag_id)
		SELECT @tenant_uuid, @run_id, id FROM screentest_tags
		WHERE tenant_uuid = @tenant_uuid AND value = @value
		ON CONFLICT DO NOTHING`,
		pgx.NamedArgs{"tenant_uuid": tenantUUID, "run_id": runID, "value": ManualOverrideTag}); err != nil {
		return fmt.Errorf("failed to link override tag to run: %w", err)
	}
	return nil
}
