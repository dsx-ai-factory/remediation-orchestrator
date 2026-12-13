// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/temporal"
)

type workloadCutoffArgs struct {
	TenantUUID uuid.UUID `json:"tenant_uuid"`
}

type workloadCutoffResult struct {
	Cutoff time.Time `json:"cutoff"`
}

type workloadPollArgs struct {
	TenantUUID uuid.UUID `json:"tenant_uuid"`
	Hostname   string    `json:"hostname"`
	Cutoff     time.Time `json:"cutoff"`
}

const (
	workloadPendingType      = "SlurmWorkloadPending"
	workloadSyncDisabledType = "WorkloadSyncDisabled"
)

var errWorkloadPending = temporal.NewApplicationErrorWithOptions(
	"waiting for a later Slurm workload read", workloadPendingType,
	temporal.ApplicationErrorOptions{Category: temporal.ApplicationErrorCategoryBenign})

func (sm *Module) checkWorkloadSync(ctx context.Context, id uuid.UUID) error {
	if err := checkWorkloadTenant(ctx, id); err != nil {
		return err
	}
	if !sm.workloadSyncEnabled {
		return temporal.NewNonRetryableApplicationError("Slurm workload sync disabled", workloadSyncDisabledType, nil)
	}
	return ctx.Err()
}

// Unlike an ordinary node wait, neither clock read depends on the maximum
// updated_at of any node. A workload read has its own start and commit.
func (sm *Module) workloadCutoff(ctx context.Context, args workloadCutoffArgs) (*workloadCutoffResult, error) {
	if err := sm.checkWorkloadSync(ctx, args.TenantUUID); err != nil {
		return nil, err
	}
	rows, err := sm.sa.pool.Query(ctx, `SELECT now()`)
	if err != nil {
		return nil, err
	}
	at, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[time.Time])
	if err != nil {
		return nil, err
	}
	return &workloadCutoffResult{Cutoff: at.UTC()}, nil
}

// Temporal records the entire error chain. Identify the failed operation
// without wrapping database errors or command output.
func (sm *Module) collectWorkload(ctx context.Context, id uuid.UUID, run workloadCommand) error {
	if err := sm.checkWorkloadSync(ctx, id); err != nil {
		return err
	}
	var members []string
	rows, err := sm.sa.pool.Query(ctx, `
		SELECT node_id FROM slurm_nodes WHERE tenant_uuid = @tenant
		GROUP BY node_id HAVING count(*) = 1`, pgx.NamedArgs{"tenant": id})
	if err == nil {
		members, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	if err != nil {
		return errors.New("workload membership lookup failed")
	}
	start, err := sm.workloadCutoff(ctx, workloadCutoffArgs{TenantUUID: id})
	if err != nil {
		return errors.New("workload cutoff read failed")
	}
	results, err := collectScheduler(ctx, run, members, defaultWorkloadLimits)
	if err != nil {
		return err
	}
	if err := sm.publishWorkload(ctx, id, start.Cutoff, results); err != nil {
		return errors.New("workload publication failed")
	}
	return nil
}

func (sm *Module) publishWorkload(ctx context.Context, id uuid.UUID, at time.Time, results map[string]*SchedulerWorkload) error {
	if err := sm.checkWorkloadSync(ctx, id); err != nil {
		return err
	}
	if at.IsZero() {
		return errors.New("missing workload read time")
	}
	at = at.UTC().Truncate(time.Microsecond)
	return pgx.BeginFunc(ctx, sm.sa.pool, func(tx pgx.Tx) error {
		// Serialize publishers by tenant, including successful empty reads.
		tag, err := tx.Exec(ctx, `
			INSERT INTO slurm_workload_snapshots (tenant_uuid, read_at) VALUES (@tenant, @at)
			ON CONFLICT (tenant_uuid) DO UPDATE SET read_at = EXCLUDED.read_at, updated_at = now()
			WHERE slurm_workload_snapshots.read_at < EXCLUDED.read_at`,
			pgx.NamedArgs{"tenant": id, "at": at})
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if _, err = tx.Exec(ctx, `CREATE TEMP TABLE workload_stage (
			node_id text, detail jsonb NOT NULL
		) ON COMMIT DROP`); err != nil {
			return err
		}
		names := make([]string, 0, len(results))
		for name := range results {
			names = append(names, name)
		}
		// Copy one encoded projection at a time. A validation failure also
		// rolls back the marker, leaving the previous set visible.
		_, err = tx.CopyFrom(ctx, pgx.Identifier{"workload_stage"}, []string{"node_id", "detail"},
			pgx.CopyFromSlice(len(names), func(i int) ([]any, error) {
				name := names[i]
				if results[name] == nil {
					return nil, errors.New("nil workload observation")
				}
				detail := *results[name]
				detail.ReadAt = &at
				data, encodeErr := schedulerProjection(&detail)
				if encodeErr != nil {
					return nil, encodeErr
				}
				return []any{name, data}, nil
			}))
		if err != nil {
			return err
		}
		// Membership may have changed during SSH. Never insert a missing
		// node or let a workload refresh satisfy an ordinary sync wait.
		_, err = tx.Exec(ctx, `
			UPDATE slurm_nodes n SET scheduler_workload = s.detail
			FROM (
				SELECT node_id FROM slurm_nodes WHERE tenant_uuid = @tenant
				GROUP BY node_id HAVING count(*) = 1
			) members LEFT JOIN workload_stage s USING (node_id)
			WHERE n.tenant_uuid = @tenant AND n.node_id = members.node_id
			  AND (n.scheduler_workload IS NOT NULL OR s.detail IS NOT NULL)`,
			pgx.NamedArgs{"tenant": id})
		return err
	})
}

func inWorkloadWindow(at, cutoff, now time.Time) bool {
	return at.After(cutoff) && !at.After(now)
}

func (sm *Module) pollWorkload(ctx context.Context, args workloadPollArgs) (*SchedulerWorkload, error) {
	if err := sm.checkWorkloadSync(ctx, args.TenantUUID); err != nil {
		return nil, err
	}
	// One statement sees either side of a publication, never a new
	// marker paired with the previous projection. Two rows prove ambiguity.
	rows, err := sm.sa.pool.Query(ctx, `
		SELECT now(), s.read_at, n.stale, n.stale_at, n.scheduler_workload
		FROM slurm_workload_snapshots s
		LEFT JOIN slurm_nodes n ON n.tenant_uuid = s.tenant_uuid AND n.node_id = @host
		WHERE s.tenant_uuid = @tenant LIMIT 2`,
		pgx.NamedArgs{"tenant": args.TenantUUID, "host": args.Hostname})
	if err != nil {
		return nil, err
	}
	type row struct {
		Now, ReadAt time.Time
		Stale       *bool
		StaleAt     *time.Time
		Detail      []byte
	}
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[row])
	if err != nil {
		return nil, err
	}
	if len(found) == 0 || !inWorkloadWindow(found[0].ReadAt, args.Cutoff, found[0].Now) {
		return nil, errWorkloadPending
	}
	r := found[0]
	unavailable := &SchedulerWorkload{Status: workloadUnknown, Reason: "snapshot_unavailable"}
	if len(found) != 1 || r.Stale == nil || r.Detail == nil {
		return unavailable, nil
	}
	var result SchedulerWorkload
	if err = jsonv2.Unmarshal(r.Detail, &result, jsonv2.RejectUnknownMembers(true)); err != nil ||
		result.ReadAt == nil || !result.ReadAt.Equal(r.ReadAt) {
		return unavailable, nil
	}
	if r.StaleAt != nil && !r.ReadAt.After(*r.StaleAt) || r.StaleAt == nil && *r.Stale {
		return nil, errWorkloadPending
	}
	data, err := schedulerProjection(&result)
	if err != nil {
		return unavailable, nil
	}
	// Missing and null fields decode to Go zero values, including the
	// empty reason on CLEAR. JSONB can reorder keys and change escaping.
	stored, expected := jsontext.Value(r.Detail), jsontext.Value(data)
	order := jsontext.ReorderRawObjects(true)
	if stored.Format(order) != nil || expected.Format(order) != nil || !bytes.Equal(stored, expected) {
		return unavailable, nil
	}
	return &result, nil
}

// Check the same contract at both ends of the JSONB boundary. In
// particular, zero-valued Go fields must not turn a partial read into CLEAR.
func schedulerProjection(s *SchedulerWorkload) ([]byte, error) {
	invalid := errors.New("invalid scheduler workload projection")
	if s.ReadAt == nil || s.ReadAt.IsZero() || s.Jobs == nil || s.OmittedJobs < 0 ||
		s.OmittedJobs > defaultWorkloadLimits.visits-len(s.Jobs) ||
		s.AllowsFreezer && !validWorkloadTracking(s.Tracking) ||
		len(s.NodeStates) > 64 || slices.ContainsFunc(s.NodeStates, func(v string) bool { return len(v) > 64 }) ||
		s.TRESUsed != nil && len(*s.TRESUsed) > 16_384 {
		return nil, invalid
	}
	jobs, err := json.Marshal(s.Jobs)
	if err != nil || len(jobs) > workloadJobBytes {
		return nil, invalid
	}
	last := -1
	for _, job := range s.Jobs {
		if job == nil || job.JobID == 0 || len(job.States) == 0 {
			return nil, invalid
		}
		priority := job.priority()
		if priority < last || s.Status == workloadClear && priority != workloadInactive {
			return nil, invalid
		}
		last = priority
	}
	node := workloadNode{States: s.NodeStates, AllocCPUs: s.AllocCPUs, AllocMemory: s.AllocMemory, TRESUsed: s.TRESUsed}
	observed := node.observation()
	switch s.Status {
	case workloadClear:
		if s.Reason != "" || s.NodeTruncated || observed.Status != workloadClear || !validWorkloadTracking(s.Tracking) {
			return nil, invalid
		}
	case workloadBusy:
		if s.Tracking != "" {
			return nil, invalid
		}
		switch s.Reason {
		case "active_job":
			if s.OmittedJobs == 0 && (len(s.Jobs) == 0 || s.Jobs[0].priority() != workloadDeciding) {
				return nil, invalid
			}
		case "allocated_resources", "node_allocated_or_completing":
			if !s.NodeTruncated && observed.Reason != s.Reason {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
	case workloadUnknown:
		switch s.Reason {
		case "private_jobs", "visibility_unverified":
			if !validWorkloadTracking(s.Tracking) {
				return nil, invalid
			}
		case "config_read_failed":
			if s.Tracking != s.Reason {
				return nil, invalid
			}
		case "node_unverified", "cleanup_conflict", "job_unverified", "queue_read_failed":
			if s.Tracking != "" {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	data, err := json.Marshal(s)
	if err != nil || len(data) > workloadResultBytes {
		return nil, invalid
	}
	return data, nil
}

func validWorkloadTracking(value string) bool {
	return value == workloadNeedsSystemdScope || value == workloadNeedsSlurmdScope ||
		value == "tracking_unverified" || value == "scope_unverified"
}
