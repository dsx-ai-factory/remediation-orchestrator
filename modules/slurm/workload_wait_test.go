// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func TestInspectNodeWorkloadLiveComputeEvidence(t *testing.T) {
	for _, kind := range []string{"unavailable", "busy", "clear", "scope missing", "no tracking"} {
		for _, populated := range []bool{true, false} {
			f := newInspection(t)
			want := "UNKNOWN"
			switch kind {
			case "unavailable":
				f.scheduler = &SchedulerWorkload{Status: "UNKNOWN", Reason: "snapshot_unavailable"}
			case "busy":
				f.scheduler, want = busyScheduler(t), "BUSY"
			case "clear":
				want = "CLEAR"
			case "scope missing":
				f.local.ActiveSystemdScope = false
			case "no tracking":
				f.scheduler.Tracking = "tracking_unverified"
			}
			if populated {
				f.local = localResult(t, "v2\n42 batch 1\ndone\n")
				want = "BUSY"
			}
			if got := f.run(t); got.Status != want || f.localRuns != 1 || f.schedulerRuns != 1 {
				t.Fatalf("%s populated=%v: scheduler=%+v local=%+v", kind, populated, got.Scheduler, got.Local)
			}
		}
	}
}

func TestInspectNodeWorkloadSyncDisabled(t *testing.T) {
	for _, populated := range []bool{true, false} {
		f := newInspection(t)
		f.sm.workloadSyncEnabled = false
		want := "UNKNOWN"
		if populated {
			f.local, want = localResult(t, "v2\n3 0 1\ndone\n"), "BUSY"
		}
		if got := f.run(t); got.Status != want || got.Scheduler.Status != "UNKNOWN" || got.Scheduler.Reason != "workload_sync_disabled" ||
			got.Scheduler.ReadAt != nil || f.schedulerRuns+f.cutoffs != 0 || f.localRuns != 1 || len(f.registry.lookups) != 1 {
			t.Fatalf("disabled: %+v, %+v", got.Scheduler, got.Local)
		}
	}
}

func TestInspectNodeWorkloadWaitDeadline(t *testing.T) {
	for _, populated := range []bool{false, true} {
		f := newInspection(t)
		f.pending = 100
		want := "UNKNOWN"
		if populated {
			f.local, want = localResult(t, "v2\n73 interactive 1\ndone\n"), "BUSY"
		}
		start := f.env.Now()
		got := f.run(t)
		// Temporal returns the last failure if the next retry would be
		// past ScheduleToClose. Eight attempts fit; the ninth does not.
		if elapsed := f.env.Now().Sub(start); elapsed > 2*time.Minute || elapsed+30*time.Second <= 2*time.Minute ||
			got.Status != want || got.Scheduler.Status != "UNKNOWN" || got.Scheduler.Reason != "timeout" ||
			got.Scheduler.ReadAt != nil || f.cutoffs != 1 || f.schedulerRuns != 8 || f.localRuns != 1 {
			t.Fatalf("elapsed=%s polls=%d scheduler=%+v local=%+v", elapsed, f.schedulerRuns, got.Scheduler, got.Local)
		}
	}
}

func TestInspectNodeWorkloadComputeAfterWait(t *testing.T) {
	for _, kind := range []string{"clear", "busy", "unknown", "cancel"} {
		f := newInspection(t)
		f.pending = 1
		f.local = localResult(t, "v2\n7 batch 1\ndone\n")
		want := "CLEAR"
		switch kind {
		case "cancel":
			f.env.RegisterDelayedCallback(f.env.CancelWorkflow, 2*time.Second)
		case "busy":
			f.scheduler, want = busyScheduler(t), "BUSY"
		case "unknown":
			f.scheduler, want = &SchedulerWorkload{Status: "UNKNOWN", Reason: "queue_read_failed"}, "UNKNOWN"
		}
		empty := localResult(t, emptyScopeOutput)
		f.env.RegisterDelayedCallback(func() {
			if len(f.registry.lookups) != 0 || f.localRuns != 0 {
				t.Error("probed before the scheduler wait ended")
			}
			f.local = empty
		}, time.Second)
		if kind == "cancel" {
			f.env.ExecuteWorkflow(f.inspect)
			if !temporal.IsCanceledError(f.env.GetWorkflowError()) || len(f.registry.lookups) != 0 || f.localRuns != 0 {
				t.Fatal("canceled inspection continued")
			}
			continue
		}
		if got := f.run(t); got.Status != want || f.localRuns != 1 || len(f.registry.lookups) != 1 || !got.Local.Empty {
			t.Fatalf("%s: %+v, %+v", kind, got.Scheduler, got.Local)
		}
	}
}

func TestInspectNodeWorkloadWaitBudget(t *testing.T) {
	for _, tc := range []struct{ interval, budget time.Duration }{
		{15 * time.Second, 2 * time.Minute},
		{time.Minute, 2 * time.Minute},
		{5 * time.Minute, 10 * time.Minute},
		{450 * time.Second, 15 * time.Minute},
		{math.MaxInt64, 15 * time.Minute},
	} {
		f := newInspection(t)
		f.sm.syncInterval = tc.interval
		f.pending = 1
		f.env.OnActivity("slurm/workload_cutoff", mock.Anything, mock.Anything).After(10*time.Second).
			Return(&workloadCutoffResult{Cutoff: f.cutoff}, nil).Once()
		f.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
			switch info.ActivityType.Name {
			case "slurm/workload_cutoff":
				if info.ScheduleToCloseTimeout != tc.budget {
					t.Errorf("cutoff: %s want %s", info.ScheduleToCloseTimeout, tc.budget)
				}
			case "slurm/poll_workload":
				if info.Attempt == 1 && info.ScheduleToCloseTimeout != tc.budget-10*time.Second {
					t.Errorf("poll: %s, original budget %s", info.ScheduleToCloseTimeout, tc.budget)
				}
			}
		})
		start := f.env.Now()
		if got := f.run(t); got.Status != "CLEAR" || f.env.Now().Sub(start) != 15*time.Second {
			t.Fatalf("did not finish on first qualifying snapshot: %+v", got)
		}
	}
	f := newInspection(t)
	f.env.OnActivity("slurm/workload_cutoff", mock.Anything, mock.Anything).After(3*time.Minute).
		Return(&workloadCutoffResult{Cutoff: f.cutoff}, nil)
	start := f.env.Now()
	if got := f.run(t); got.Scheduler.ReadAt != nil || f.schedulerRuns != 0 || f.localRuns != 1 || f.env.Now().Sub(start) != 2*time.Minute {
		t.Fatalf("cutoff exhausted budget: %+v", got.Scheduler)
	}
}

func TestInspectNodeWorkloadPollingPolicy(t *testing.T) {
	for _, override := range []string{"", "200ms"} {
		var ordinary, workload workflow.ActivityOptions
		pollingRetryPolicy(override)(&ordinary)
		workloadPollingPolicy(override)(&workload)
		want := temporal.RetryPolicy{InitialInterval: 5 * time.Second, BackoffCoefficient: 1.4, MaximumInterval: 30 * time.Second}
		nodeCap := 5 * time.Minute
		if override != "" {
			nodeCap = 200 * time.Millisecond
			want = temporal.RetryPolicy{InitialInterval: nodeCap, BackoffCoefficient: 1, MaximumInterval: nodeCap}
		}
		p := workload.RetryPolicy
		if p.MaximumInterval != want.MaximumInterval || p.InitialInterval != want.InitialInterval || p.BackoffCoefficient != want.BackoffCoefficient ||
			ordinary.RetryPolicy.MaximumInterval != nodeCap {
			t.Fatalf("%s: ordinary=%+v workload=%+v", override, ordinary.RetryPolicy, p)
		}
	}
	f := newInspection(t)
	f.pending = 2
	start := f.env.Now()
	var pollID string
	f.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if info.ActivityType.Name == "slurm/poll_workload" {
			if pollID != "" && info.ActivityID != pollID {
				t.Error("scheduled another poll instead of retrying")
			}
			pollID = info.ActivityID
		}
	})
	f.run(t)
	if len(f.polls) != 3 || f.polls[0] != f.polls[2] || f.env.Now().Sub(start) != 12*time.Second {
		t.Fatalf("polls: %+v", f.polls)
	}
}

func TestInspectNodeWorkloadStopsOnConfirmedUnavailability(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget, "other-node")
	d.publish(t, d.at, idleScheduler().collect(t, workloadTarget))
	seedSlurmRowsForTenant(t, d.sa.pool, d.id, "other", d.at)
	d.publish(t, d.at.Add(time.Second), nil)
	for _, name := range []string{workloadTarget, "missing", "other-node"} {
		f := newInspection(t)
		f.cutoff = d.at
		f.hostname, f.wantCompute.Host, f.registry.Nodes[1].Hostname = name, name, name
		f.env.RegisterActivityWithOptions(d.pollWorkload, activity.RegisterOptions{Name: "slurm/poll_workload", DisableAlreadyRegisteredCheck: true})
		start := f.env.Now()
		if got := f.run(t); got.Scheduler.Status != "UNKNOWN" || got.Scheduler.ReadAt != nil || f.localRuns != 1 || !f.env.Now().Equal(start) {
			t.Fatalf("waited for unavailable host %s: %+v", name, got.Scheduler)
		}
	}
}

func TestInspectNodeWorkloadComputeDeadline(t *testing.T) {
	for _, setup := range []time.Duration{100 * time.Second, 3 * time.Minute} {
		f := newInspection(t)
		f.scheduler, f.pending = busyScheduler(t), 1
		f.registry.beforeLookup = func(ctx workflow.Context, _ noderegistry.ListNodesWithFiltersArgs) error {
			return workflow.NewTimer(ctx, setup).Get(ctx, nil)
		}
		var probes int
		f.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
			if info.ActivityType.Name == "slurm/inspect_local_workload" {
				probes++
				if info.StartToCloseTimeout != 20*time.Second || info.ScheduleToCloseTimeout != 20*time.Second {
					t.Errorf("renewed budget: %+v", info)
				}
			}
		})
		f.env.OnActivity("slurm/inspect_local_workload", mock.Anything, mock.Anything).After(time.Minute).Return(f.local, nil)
		start := f.env.Now()
		got := f.run(t)
		if elapsed := f.env.Now().Sub(start); elapsed != 125*time.Second || got.Status != "BUSY" || got.Local.Status != "UNKNOWN" ||
			got.Local.Reason != "timeout" || (probes == 1) != (setup < 2*time.Minute) {
			t.Fatalf("elapsed=%v probes=%d result=%+v", elapsed, probes, got.Local)
		}
	}
}

func TestInspectNodeWorkloadDatabaseCutoff(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	d.sync(t, time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC), workloadTarget)
	before, err := d.sa.getLastUpdateTime(d.ctx, getLastUpdateTimeArgs{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := d.workloadCutoff(d.ctx, workloadCutoffArgs{TenantUUID: d.id})
	if err != nil || result.Cutoff.Before(before.Now) || !result.Cutoff.Before(before.LastUpdateTime) {
		t.Fatalf("wrong cutoff: %+v, %v", result, err)
	}
	f := newInspection(t)
	f.env.OnActivity("slurm/workload_cutoff", mock.Anything, mock.Anything).Return(nil, errors.New("transient")).Once()
	f.env.OnActivity("slurm/workload_cutoff", mock.Anything, mock.Anything).Return(result, nil).Once()
	f.cutoff, f.pending = result.Cutoff, 1
	if got := f.run(t); got.Status != "CLEAR" || len(f.polls) != 2 || f.polls[0] != f.polls[1] {
		t.Fatalf("polls: %+v", f.polls)
	}
	f.env.AssertExpectations(t)
}

func TestInspectNodeWorkloadFirstObservation(t *testing.T) {
	f := newInspection(t)
	s := idleScheduler()
	s.jobs = ""
	f.scheduler, f.pending = s.inspect(t, "UNKNOWN", false), 1
	if got := f.run(t); got.Scheduler.ReadAt == nil || got.Scheduler.Status != "UNKNOWN" || got.Scheduler.AllocCPUs == nil ||
		f.schedulerRuns != 2 || f.localRuns != 1 {
		t.Fatalf("lost first partial observation: %+v", got.Scheduler)
	}
	for _, name := range []string{"slurm/workload_cutoff", "slurm/poll_workload"} {
		f := newInspection(t)
		f.local = localResult(t, "v2\n4 batch 1\ndone\n")
		f.env.OnActivity(name, mock.Anything, mock.Anything).Return(nil, temporal.NewNonRetryableApplicationError("missing activity", "NotFound", nil)).Once()
		if got := f.run(t); got.Scheduler.ReadAt != nil || got.Status != "BUSY" || f.localRuns != 1 || f.schedulerRuns != 0 {
			t.Fatalf("%s: %+v", name, got)
		}
	}
}

func TestInspectNodeWorkloadRequiresTenant(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		for _, scope := range []string{"", "bad", uuid.Nil.String(), "conflict"} {
			f := newInspection(t)
			f.sm.workloadSyncEnabled = enabled
			f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
				if scope == "conflict" {
					ctx = identity.WithIdentityInWorkflow(tenantcontext.WithTenantUUID(ctx, f.id.String()), conflictingWorkloadIdentity())
				} else if scope != "" {
					ctx = tenantcontext.WithTenantUUID(ctx, scope)
				}
				_, err := f.sm.InspectNodeWorkload(ctx, workloadTarget)
				return err
			})
			if f.env.GetWorkflowError() == nil || f.cutoffs+f.schedulerRuns+f.localRuns+len(f.registry.lookups) != 0 {
				t.Fatalf("accepted tenant %q, enabled=%v", scope, enabled)
			}
		}
	}
	f := newInspection(t)
	f.id, f.scheduler = uuid.New(), busyScheduler(t)
	if got := f.run(t); got.Status != "BUSY" || f.localRuns != 0 || got.Local.Status != "UNKNOWN" {
		t.Fatalf("wrong compute tenant: %+v", got)
	}
}

func TestInspectNodeWorkloadDispatchDisabled(t *testing.T) {
	for _, cutoff := range []bool{true, false} {
		f := newInspection(t)
		off := &Module{}
		if cutoff {
			f.env.RegisterActivityWithOptions(off.workloadCutoff, activity.RegisterOptions{Name: "slurm/workload_cutoff", DisableAlreadyRegisteredCheck: true})
		} else {
			f.env.RegisterActivityWithOptions(off.pollWorkload, activity.RegisterOptions{Name: "slurm/poll_workload", DisableAlreadyRegisteredCheck: true})
		}
		start := f.env.Now()
		if got := f.run(t); got.Scheduler.Status != "UNKNOWN" || got.Scheduler.Reason != "workload_sync_disabled" ||
			got.Scheduler.ReadAt != nil || !start.Equal(f.env.Now()) || f.localRuns != 1 {
			t.Fatalf("disabled at cutoff=%v: %+v", cutoff, got.Scheduler)
		}
	}
}
