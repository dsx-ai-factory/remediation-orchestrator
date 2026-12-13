// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

type workloadDB struct {
	*Module
	id  uuid.UUID
	ctx context.Context
	at  time.Time
}

func newWorkloadDB(t *testing.T, names ...string) workloadDB {
	t.Helper()
	sm := &Module{sa: &slurmActivities{pool: dbtest.NewMaestroTestDB(t)}, workloadSyncEnabled: true}
	d := workloadDB{Module: sm, at: time.Date(2025, 1, 1, 0, 0, 0, 456000, time.UTC)}.scope(t, tenant.DefaultTenantUUID)
	d.sync(t, d.at.Add(-time.Minute), names...)
	return d
}

func (d workloadDB) scope(t *testing.T, id uuid.UUID) workloadDB {
	d.ctx = tenantcontext.WithTenantUUIDInContext(t.Context(), id.String())
	d.id = id
	return d
}

func (d workloadDB) sync(t *testing.T, at time.Time, names ...string) {
	t.Helper()
	rows := SlurmDBRowsContent{ReadAt: at}
	for _, n := range names {
		rows.NodeRows = append(rows.NodeRows, NodeRowContent{NodeID: n, ScontrolState: []string{"IDLE"}})
	}
	if err := SetSlurmDB(d.ctx, d.sa.pool, rows); err != nil {
		t.Fatal(err)
	}
}

func (d workloadDB) publish(t *testing.T, at time.Time, observations map[string]*SchedulerWorkload) {
	t.Helper()
	if err := d.publishWorkload(d.ctx, d.id, at, observations); err != nil {
		t.Fatal(err)
	}
}

func (d workloadDB) args(host string, cutoff time.Time) workloadPollArgs {
	return workloadPollArgs{TenantUUID: d.id, Hostname: host, Cutoff: cutoff}
}

func (d workloadDB) expect(t *testing.T, host string, cutoff, at time.Time, status string) *SchedulerWorkload {
	t.Helper()
	got, err := d.pollWorkload(d.ctx, d.args(host, cutoff))
	if status == "pending" {
		if !errors.Is(err, errWorkloadPending) || got != nil {
			t.Fatalf("%s: expected retry, got %+v, %v", host, got, err)
		}
		return nil
	}
	if err != nil || got == nil || got.Status != status || (got.ReadAt == nil) != at.IsZero() ||
		got.ReadAt != nil && !got.ReadAt.Equal(at) || at.IsZero() && (len(got.Jobs) != 0 || got.AllocCPUs != nil || got.Tracking != "") {
		t.Fatalf("%s: want %s at %v, got %+v, %v", host, status, at, got, err)
	}
	return got
}

func workloadRow[T any](t *testing.T, d workloadDB, scan pgx.RowToFunc[T], query string, args ...any) T {
	t.Helper()
	rows, err := d.sa.pool.Query(d.ctx, query, args...)
	if err != nil {
		t.Fatal(err)
	}
	value, err := pgx.CollectExactlyOneRow(rows, scan)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func (d workloadDB) marker(t *testing.T) time.Time {
	t.Helper()
	return workloadRow(t, d, pgx.RowTo[time.Time], `SELECT read_at FROM slurm_workload_snapshots WHERE tenant_uuid = @id`,
		pgx.NamedArgs{"id": d.id})
}

func busyScheduler(t *testing.T) *SchedulerWorkload {
	t.Helper()
	s := idleScheduler()
	s.jobs = slurmList("jobs", jobRow(1, "COMPLETED"), jobRow(2, "RUNNING"))
	return s.inspect(t, "BUSY", false)
}

func TestWorkloadReadMustStartAfterInspection(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget, "node02")
	other := d.scope(t, uuid.New())
	other.sync(t, d.at, workloadTarget)
	observations := twoNodeScheduler().collect(t, workloadTarget, "node02")
	other.publish(t, d.at.Add(time.Minute), observations)
	for _, read := range []time.Time{d.at.Add(-time.Second), d.at} {
		d.publish(t, read, observations)
		d.sync(t, d.at.Add(time.Hour), workloadTarget, "node02")
		d.expect(t, workloadTarget, d.at, time.Time{}, "pending")
	}
	next := d.at.Add(time.Second)
	observations[workloadTarget] = busyScheduler(t)
	d.publish(t, next, observations)
	d.expect(t, workloadTarget, d.at, next, "BUSY")
	d.expect(t, "node02", d.at, next, "CLEAR")
	other.expect(t, workloadTarget, d.at, d.at.Add(time.Minute), "CLEAR")
}

func TestWorkloadSnapshotCompletion(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	d.expect(t, workloadTarget, d.at, time.Time{}, "pending")
	rows := idleScheduler().collect(t, workloadTarget)
	d.publish(t, d.at, rows)
	next := d.at.Add(time.Second)
	d.publish(t, next, nil)
	type metadata struct {
		ID                   uuid.UUID
		CreatedAt, UpdatedAt time.Time
	}
	// Backdate the audit fields so advancing updated_at never depends on clock resolution.
	if _, err := d.sa.pool.Exec(d.ctx, `UPDATE slurm_workload_snapshots
		SET created_at = now() - interval '2 days', updated_at = now() - interval '1 day'
		WHERE tenant_uuid = @id`, pgx.NamedArgs{"id": d.id}); err != nil {
		t.Fatal(err)
	}
	audit := func() metadata {
		t.Helper()
		return workloadRow(t, d, pgx.RowToStructByPos[metadata],
			`SELECT id, created_at, updated_at FROM slurm_workload_snapshots WHERE tenant_uuid = @id`, pgx.NamedArgs{"id": d.id})
	}
	before := audit()
	for _, at := range []time.Time{next, d.at} {
		d.publish(t, at, rows)
		d.expect(t, workloadTarget, d.at, time.Time{}, "UNKNOWN")
		if !d.marker(t).Equal(next) || audit() != before {
			t.Fatal("older or equal read changed the marker")
		}
	}
	later := next.Add(time.Second)
	d.publish(t, later, rows)
	d.expect(t, workloadTarget, next, later, "CLEAR")
	if after := audit(); after.ID != before.ID || !after.CreatedAt.Equal(before.CreatedAt) || !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("marker audit fields: before=%+v after=%+v", before, after)
	}
}

func TestWorkloadSnapshotTenantReplacement(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget, "node02")
	b := d.scope(t, uuid.New())
	b.sync(t, d.at, workloadTarget)
	rows := twoNodeScheduler().collect(t, workloadTarget, "node02")
	d.publish(t, d.at, rows)
	b.publish(t, d.at, rows)
	next := d.at.Add(time.Second)
	d.publish(t, next, map[string]*SchedulerWorkload{workloadTarget: busyScheduler(t)})
	d.expect(t, "node02", d.at, time.Time{}, "UNKNOWN")
	d.expect(t, "Node01", d.at, time.Time{}, "UNKNOWN")
	b.expect(t, workloadTarget, d.at.Add(-time.Second), d.at, "CLEAR")
	d.sync(t, next, workloadTarget, "node02", "node03")
	if _, err := d.sa.pool.Exec(d.ctx, `ALTER TABLE slurm_nodes ADD CHECK (
		node_id <> 'node01' OR scheduler_workload->>'status' <> 'CLEAR') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	if err := d.publishWorkload(d.ctx, d.id, next.Add(time.Second), rows); err == nil {
		t.Fatal("expected failure after writing marker")
	}
	d.expect(t, workloadTarget, d.at, next, "BUSY")
	if !d.marker(t).Equal(next) || !b.marker(t).Equal(d.at) || countSlurmRowsForTenant(t, d.sa.pool, d.id).nodes != 3 {
		t.Fatal("failed replacement affected another tenant, ordinary rows or marker")
	}
}

func TestWorkloadRefreshRejectsOlderWrites(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	old := idleScheduler().collect(t, workloadTarget)
	newer := d.at.Add(time.Second)
	d.publish(t, newer, map[string]*SchedulerWorkload{workloadTarget: busyScheduler(t)})
	d.publish(t, d.at, old)
	d.expect(t, workloadTarget, d.at, newer, "BUSY")
	for i := range 2 {
		at := newer.Add(time.Duration(i+1) * time.Minute)
		d.sync(t, at)
		if i != 0 {
			d.publish(t, at, nil)
		}
		d.publish(t, at.Add(-time.Second), old)
		if got := countSlurmRowsForTenant(t, d.sa.pool, d.id).nodes; got != 0 {
			t.Fatalf("reinserted %d removed nodes", got)
		}
		d.sync(t, at.Add(time.Second), workloadTarget)
		d.expect(t, workloadTarget, d.at, time.Time{}, "UNKNOWN")
	}
}

func TestWorkloadRefreshCommittedMembership(t *testing.T) {
	const duplicate = "other-node"
	d := newWorkloadDB(t, workloadTarget, duplicate)
	rows := map[string]*SchedulerWorkload{workloadTarget: busyScheduler(t), duplicate: busyScheduler(t)}
	d.sync(t, d.at, workloadTarget, duplicate)
	d.publish(t, d.at, rows)
	d.sync(t, d.at.Add(time.Minute), workloadTarget, duplicate)
	cutoff := d.at.Add(-time.Second)
	d.expect(t, duplicate, cutoff, d.at, "BUSY")
	seedSlurmRowsForTenant(t, d.sa.pool, d.id, "other", d.at)
	d.expect(t, duplicate, cutoff, time.Time{}, "UNKNOWN")
	next := d.at.Add(time.Second)
	d.publish(t, next, rows)
	d.expect(t, duplicate, cutoff, time.Time{}, "UNKNOWN")
	d.expect(t, workloadTarget, cutoff, next, "BUSY")
	n := workloadRow(t, d, pgx.RowTo[int], `SELECT count(*) FROM slurm_nodes
		WHERE node_id = 'other-node' AND (scheduler_workload->>'read_at')::timestamptz = @at`,
		pgx.NamedArgs{"at": next})
	if n != 0 {
		t.Fatalf("updated %d duplicate rows", n)
	}
	s := twoNodeScheduler()
	s.nodes = slurmList("nodes", idleNode, idleRow(duplicate))
	if err := d.collectWorkload(d.ctx, d.id, s.runner(t, s.responses(t))); err != nil {
		t.Fatal(err)
	}
	d.expect(t, duplicate, cutoff, time.Time{}, "UNKNOWN")
	d.expect(t, workloadTarget, cutoff, d.marker(t), "CLEAR")
}

func TestWorkloadReadAfterStaleMark(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	rows := idleScheduler().collect(t, workloadTarget)
	cutoff := d.at.Add(-time.Minute)
	d.publish(t, d.at, rows)
	mark := func(stale bool, at any) {
		t.Helper()
		if _, err := d.sa.pool.Exec(d.ctx, `UPDATE slurm_nodes SET stale = @stale, stale_at = @at`,
			pgx.NamedArgs{"stale": stale, "at": at}); err != nil {
			t.Fatal(err)
		}
	}
	mark(false, nil)
	d.expect(t, workloadTarget, cutoff, d.at, "CLEAR")
	mark(true, d.at.Add(-time.Second))
	d.expect(t, workloadTarget, cutoff, d.at, "CLEAR")
	for _, at := range []any{nil, d.at, d.at.Add(time.Second)} {
		mark(true, at)
		d.expect(t, workloadTarget, cutoff, time.Time{}, "pending")
	}
	d.sync(t, d.at.Add(time.Minute), workloadTarget)
	d.expect(t, workloadTarget, cutoff, time.Time{}, "pending")
	mark(true, d.at)
	later := d.at.Add(time.Minute)
	d.publish(t, later, rows)
	d.expect(t, workloadTarget, cutoff, later, "CLEAR")
	if !workloadRow(t, d, pgx.RowTo[bool], `SELECT stale FROM slurm_nodes`) {
		t.Fatal("workload write cleared stale")
	}
}

func TestWorkloadSnapshotObservationWindow(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	args := workloadCutoffArgs{TenantUUID: d.id}
	result, err := d.workloadCutoff(d.ctx, args)
	if err != nil {
		t.Fatal(err)
	}
	now := result.Cutoff
	cutoff := now.Add(-time.Minute)
	at := now.Add(-30 * time.Second)
	if !inWorkloadWindow(now, cutoff, now) || inWorkloadWindow(now.Add(time.Microsecond), cutoff, now) {
		t.Fatal("database upper bound must be inclusive")
	}
	rows := idleScheduler().collect(t, workloadTarget)
	ctx, cancel := context.WithCancel(d.ctx)
	cancel()
	if err := d.publishWorkload(ctx, d.id, at, rows); err == nil {
		t.Fatal("published after cancellation")
	}
	d.expect(t, workloadTarget, cutoff, time.Time{}, "pending")
	d.publish(t, at, rows)
	d.expect(t, workloadTarget, cutoff, at, "CLEAR")
	d.publish(t, now.Add(time.Hour), rows)
	d.expect(t, workloadTarget, cutoff, time.Time{}, "pending")
}

func TestWorkloadRefreshDoesNotEndNodeWait(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	before, err := d.sa.getLastUpdateTime(d.ctx, getLastUpdateTimeArgs{})
	if err != nil {
		t.Fatal(err)
	}
	readOrdinary := func() string {
		t.Helper()
		return workloadRow(t, d, pgx.RowTo[string], `SELECT (to_jsonb(n) - 'scheduler_workload')::text FROM slurm_nodes n`)
	}
	original := readOrdinary()
	wait := checkIfLastUpdateAfterArgs{MinimumTime: before.minimumTime()}
	for _, rows := range []map[string]*SchedulerWorkload{idleScheduler().collect(t, workloadTarget), nil} {
		at, clockErr := d.workloadCutoff(d.ctx, workloadCutoffArgs{TenantUUID: d.id})
		if clockErr != nil {
			t.Fatal(clockErr)
		}
		d.publish(t, at.Cutoff, rows)
		if rows != nil {
			d.expect(t, workloadTarget, wait.MinimumTime, at.Cutoff, "CLEAR")
		}
		if _, pollErr := d.sa.checkIfLastUpdateAfter(d.ctx, wait); pollErr == nil || readOrdinary() != original {
			t.Fatal("workload publication changed an ordinary sync field")
		}
	}
	d.sync(t, time.Time{}, workloadTarget)
	if _, err := d.sa.checkIfLastUpdateAfter(d.ctx, wait); err != nil {
		t.Fatal(err)
	}
}

func TestWorkloadSnapshotProjection(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	s := idleScheduler()
	s.nodes = slurmList("nodes", strings.Replace(idleNode, `"alloc_cpus":0,`, "", 1))
	busy := busyScheduler(t)
	busy.OmittedJobs = 11
	queue, config := idleScheduler(), idleScheduler()
	queue.failCommand, config.failCommand = "squeue", "show config"
	clear := idleScheduler().inspect(t, "CLEAR", true)
	for i, want := range []*SchedulerWorkload{
		busy, s.inspect(t, "UNKNOWN", false),
		queue.inspect(t, "UNKNOWN", false), config.inspect(t, "UNKNOWN", true),
		slurmdScheduler().inspect(t, "CLEAR", true), freezerScheduler().inspect(t, "CLEAR", true), clear,
	} {
		at := d.at.Add(time.Duration(i+1) * time.Second)
		d.publish(t, at, map[string]*SchedulerWorkload{workloadTarget: want})
		got := d.expect(t, workloadTarget, d.at, at, want.Status)
		got.ReadAt = nil
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round-trip: %+v want %+v", got, want)
		}
		raw := workloadRow(t, d, pgx.RowTo[string], `SELECT scheduler_workload::text FROM slurm_nodes`)
		if strings.Contains(raw, "not for history") {
			t.Fatalf("projection: %s", raw)
		}
	}
	last := d.marker(t)
	for _, bad := range []*SchedulerWorkload{
		nil,
		{},
		{Status: "CLEAR"},
		{Status: "UNKNOWN", Reason: "fake"},
		{Status: "BUSY", Reason: "active_job", Jobs: []*WorkloadJob{nil}},
		{Status: "BUSY", Reason: "active_job", Jobs: []*WorkloadJob{{JobID: 1, States: []string{strings.Repeat("x", 8192)}}}},
	} {
		if err := d.publishWorkload(d.ctx, d.id, last.Add(time.Minute), map[string]*SchedulerWorkload{workloadTarget: bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
		d.expect(t, workloadTarget, d.at, last, "CLEAR")
	}
	clear.ReadAt = &last
	raw, err := json.Marshal(clear)
	if err != nil {
		t.Fatal(err)
	}
	for _, patch := range []string{
		`{"status":"unrecognized"}`, `{"reason":"active_job"}`, `{"read_at":"2000-01-01T00:00:00Z"}`,
		`{"status":"UNKNOWN","reason":"timeout","tracking":""}`,
		`{"status":"UNKNOWN","reason":"timeout","tracking":"timeout"}`,
		`{"status":"UNKNOWN","reason":"config_read_failed","tracking":"config_read_failed","allows_freezer":true}`,
		`{"tracking":"unrecognized"}`, `{"alloc_cpus":null}`, `{"alloc_memory":12}`, `{"node_states":["DOWN"]}`,
		`{"jobs":[{"job_id":0}]}`, `{"jobs":[{"job_id":1,"states":["RUNNING"]}]}`, `{"omitted_jobs":-1}`,
		`{"node_truncated":true}`, `{"raw":"extra"}`, `{"jobs":null}`, `{"tracking":null}`,
		`{"reason":null}`, `{"omitted_jobs":null}`,
	} {
		if _, err := d.sa.pool.Exec(d.ctx, `UPDATE slurm_nodes SET scheduler_workload = @raw::jsonb || @patch::jsonb`,
			pgx.NamedArgs{"raw": raw, "patch": patch}); err != nil {
			t.Fatal(err)
		}
		d.expect(t, workloadTarget, d.at, time.Time{}, "UNKNOWN")
	}
	for _, missing := range []string{"reason", "omitted_jobs"} {
		if _, err := d.sa.pool.Exec(d.ctx, `UPDATE slurm_nodes SET scheduler_workload = @raw::jsonb - @key::text`,
			pgx.NamedArgs{"raw": raw, "key": missing}); err != nil {
			t.Fatal(err)
		}
		d.expect(t, workloadTarget, d.at, time.Time{}, "UNKNOWN")
	}
}

func conflictingWorkloadIdentity() identity.Identity {
	return identity.Identity{TenantIdentity: identity.TenantIdentity{TenantID: "other", TenantUUID: "20000000-0000-0000-0000-000000000002"}}
}

func TestWorkloadStoreRequiresTenant(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	b := d.scope(t, uuid.New())
	b.sync(t, d.at, workloadTarget)
	d.publish(t, d.at, idleScheduler().collect(t, workloadTarget))
	b.publish(t, d.at, map[string]*SchedulerWorkload{workloadTarget: busyScheduler(t)})
	before := d.at.Add(-time.Second)
	for _, ctx := range []context.Context{
		t.Context(), b.ctx, tenantcontext.WithTenantUUIDInContext(t.Context(), "bad"),
		tenantcontext.WithTenantUUIDInContext(t.Context(), uuid.Nil.String()), identity.WithIdentity(d.ctx, conflictingWorkloadIdentity()),
	} {
		if err := d.publishWorkload(ctx, d.id, d.at.Add(time.Minute), nil); err == nil {
			t.Fatal("unscoped publication")
		}
		if _, err := d.pollWorkload(ctx, d.args(workloadTarget, before)); err == nil {
			t.Fatal("unscoped read")
		}
		if _, err := d.workloadCutoff(ctx, workloadCutoffArgs{TenantUUID: d.id}); err == nil {
			t.Fatal("unscoped cutoff")
		}
	}
	d.expect(t, workloadTarget, before, d.at, "CLEAR")
	b.expect(t, workloadTarget, before, d.at, "BUSY")
}
