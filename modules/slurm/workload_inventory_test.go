// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestWorkloadSyncMembership(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget, "excluded", "future")
	d.publish(t, d.at, map[string]*SchedulerWorkload{"excluded": busyScheduler(t)})
	d.sync(t, d.at.Add(time.Second), workloadTarget, "future")
	s := idleScheduler()
	s.nodes = slurmList("nodes", idleNode, idleRow("excluded"), idleRow("new"))
	s.jobs = slurmList("jobs", assignedJob(1, "excluded,new", "RUNNING"))
	before, err := d.workloadCutoff(d.ctx, workloadCutoffArgs{TenantUUID: d.id})
	if err != nil {
		t.Fatal(err)
	}
	run := s.runner(t, s.responses(t))
	var first time.Time
	if err := d.collectWorkload(d.ctx, d.id, func(ctx context.Context, cmd string, read func(io.Reader) error) error {
		if first.IsZero() {
			clock, clockErr := d.workloadCutoff(ctx, workloadCutoffArgs{TenantUUID: d.id})
			if clockErr != nil {
				return clockErr
			}
			first = clock.Cutoff
			// This host did not belong to the ordinary set when collection started.
			d.sync(t, first, workloadTarget, "future", "new")
		}
		return run(ctx, cmd, read)
	}); err != nil {
		t.Fatal(err)
	}
	at := d.marker(t)
	if at.Before(before.Cutoff) || at.After(first) || countSlurmRowsForTenant(t, d.sa.pool, d.id).nodes != 3 {
		t.Fatalf("workload read=%v, before=%v, first command=%v", at, before.Cutoff, first)
	}
	d.expect(t, workloadTarget, d.at, at, "CLEAR")
	for _, name := range []string{"future", "excluded", "new"} {
		d.expect(t, name, d.at, time.Time{}, "UNKNOWN")
	}
}

func TestWorkloadInventoryFailureKeepsInspectionPending(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	d.publish(t, d.at, idleScheduler().collect(t, workloadTarget))
	s := idleScheduler()
	s.jobs = slurmList("jobs", jobRow(1, "RUNNING"))
	responses := s.responses(t)
	s.failCommand = "show node"
	if err := d.collectWorkload(d.ctx, d.id, s.runner(t, responses)); err == nil || err.Error() != "workload node inventory failed" || len(s.commands) != 2 {
		t.Fatalf("inventory error=%v, commands=%v", err, s.commands)
	}
	d.expect(t, workloadTarget, d.at, time.Time{}, "pending")
	d.expect(t, workloadTarget, d.at.Add(-time.Second), d.at, "CLEAR")

	s.failCommand = ""
	if err := d.collectWorkload(d.ctx, d.id, s.runner(t, responses)); err != nil {
		t.Fatal(err)
	}
	d.expect(t, workloadTarget, d.at, d.marker(t), "BUSY")
}

func TestWorkloadRefreshInventoryIdentity(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget, "node02")
	s := twoNodeScheduler()
	d.publish(t, d.at, s.collect(t, workloadTarget, "node02"))
	for _, bad := range []string{
		`{}`, `null`, `{"name":"x"}`, `{"hostname":"x"}`,
		`{"name":"x","hostname":""}`, `{"name":null,"hostname":"x"}`, `{"name":"","hostname":null}`,
	} {
		for _, rows := range [][]string{{idleNode, bad}, {bad, idleNode}} {
			s.nodes = slurmList("nodes", rows...)
			if err := d.collectWorkload(d.ctx, d.id, s.runner(t, s.responses(t))); err == nil || !d.marker(t).Equal(d.at) {
				t.Fatalf("accepted unnamed row %s", bad)
			}
		}
	}
	s.nodes = slurmList("nodes", idleNode, idleRow("node02"), `{"name":"excluded","hostname":"node01"}`)
	if err := d.collectWorkload(d.ctx, d.id, s.runner(t, s.responses(t))); err != nil {
		t.Fatal(err)
	}
	at := d.marker(t)
	d.expect(t, workloadTarget, d.at, time.Time{}, "UNKNOWN")
	d.expect(t, "node02", d.at, at, "CLEAR")
	s.nodes = slurmList("nodes")
	if err := d.collectWorkload(d.ctx, d.id, s.runner(t, s.responses(t))); err != nil {
		t.Fatal(err)
	}
	d.expect(t, "node02", at, time.Time{}, "UNKNOWN")
}
