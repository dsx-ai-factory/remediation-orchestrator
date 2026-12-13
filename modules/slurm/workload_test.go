// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/neilotoole/slogt"
	"go.opentelemetry.io/otel/metric/noop"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/metrics"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/workflows"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/scriptrt"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenant"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/workflowexec"
)

// The registry counts and fetches separately. The ordinary mock always returns
// a consistent count, so allow a change between the two queries.
type inspectionRegistry struct {
	noderegistry.MockNodeRegistry
	total        *int
	lookups      []noderegistry.ListNodesWithFiltersArgs
	beforeLookup func(workflow.Context, noderegistry.ListNodesWithFiltersArgs) error
}

func (r *inspectionRegistry) ListNodesWithFilters(ctx workflow.Context, args noderegistry.ListNodesWithFiltersArgs) (*noderegistry.ListNodesWithFiltersResult, error) {
	r.lookups = append(r.lookups, args)
	if r.beforeLookup != nil {
		if err := r.beforeLookup(ctx, args); err != nil {
			return nil, err
		}
	}
	result, err := r.MockNodeRegistry.ListNodesWithFilters(ctx, args)
	if err == nil && r.total != nil && len(args.ExactHostnamesFilter) != 0 {
		result.Total = *r.total
	}
	return result, err
}

type inspectionFixture struct {
	sm                                *Module
	registry                          *inspectionRegistry
	registryModule                    *noderegistry.Module
	env                               *testsuite.TestWorkflowEnvironment
	scheduler                         *SchedulerWorkload
	local                             *LocalWorkload
	schedulerErr, localErr            error
	cutoffs, schedulerRuns, localRuns int
	cutoff                            time.Time
	id                                uuid.UUID
	hostname                          string
	pending                           int
	polls                             []workloadPollArgs
	wantControl, wantCompute          ssh.NodeTarget
}

func newInspection(t *testing.T) *inspectionFixture {
	t.Helper()
	return newInspectionWithTransport(t, false)
}

func newInspectionWithTransport(t *testing.T, useTeleport bool) *inspectionFixture {
	t.Helper()
	current := noderegistry.SyncInfo{Status: noderegistry.SyncStatusCurrent}
	r := &inspectionRegistry{}
	r.Nodes = []*noderegistry.DatacenterNode{
		{DatacenterNodeID: "control", Hostname: "management", Tags: []string{"control-host"}, Sync: current},
		{DatacenterNodeID: "compute", Hostname: workloadTarget, Sync: current},
	}
	for _, node := range r.Nodes {
		node.TenantUUID = tenant.DefaultTenantUUID
		node.Identifiers = map[string]*noderegistry.SystemNodeIdentifier{
			"teleport": {SystemNodeID: "tp-" + node.DatacenterNodeID},
		}
	}
	w := worker.NewMockWorker()
	nr, err := noderegistry.NewModule(w, nil, metrics.NewModule(w, noop.NewMeterProvider(), "test", slogt.New(t)),
		nil, nil, nil, "", nil, workflowexec.NewTenantExecutor(workflowexec.ModeSingle))
	if err != nil {
		t.Fatal(err)
	}
	transport, err := ssh.NewModule(&ssh.ModuleConfig{
		User: "test", KnownHostsFile: "known_hosts", UseTeleport: &useTeleport,
	}, w, nr, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{
		noderegistry: r, ssh: transport, scontrolNodeTag: "control-host", workloadSyncEnabled: true,
		syncEnabled: true, syncInterval: time.Minute, slurmUpdatesPerSecond: 1,
	}
	m.registerWorkloadActivities(w, "")
	env := (&testsuite.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetContextPropagators([]workflow.ContextPropagator{tenantcontext.NewPropagator()})
	f := &inspectionFixture{
		sm: m, registry: r, registryModule: nr, env: env, hostname: workloadTarget,
		id: tenant.DefaultTenantUUID, cutoff: time.Unix(1700000000, 0).UTC(),
		wantControl: ssh.NodeTarget{Host: "management", UseTeleport: useTeleport},
		wantCompute: ssh.NodeTarget{Host: workloadTarget, UseTeleport: useTeleport},
		scheduler:   idleScheduler().inspect(t, "CLEAR", true),
		local:       localResult(t, emptyScopeOutput),
	}
	if useTeleport {
		f.wantControl.TeleportNodeID = "tp-control"
		f.wantCompute.TeleportNodeID = "tp-compute"
	}
	// A sync after the filtered listing can change both the address and the tags.
	env.RegisterActivityWithOptions(func(_ context.Context, args struct{ DatacenterNodeID string }) (map[string]any, error) {
		t.Errorf("unexpected second lookup of %s by ID", args.DatacenterNodeID)
		return map[string]any{"DatacenterNode": &noderegistry.DatacenterNode{
			DatacenterNodeID: args.DatacenterNodeID, Version: 1, Sync: current,
			Hostname: "changed-" + args.DatacenterNodeID, IP: netip.MustParseAddr("192.0.2.99"),
		}}, nil
	}, activity.RegisterOptions{Name: "noderegistry/get_node_by_id"})
	env.RegisterActivityWithOptions(func(ctx context.Context, args workloadCutoffArgs) (*workloadCutoffResult, error) {
		f.cutoffs++
		if args.TenantUUID != f.id || tenantcontext.FromActivityContext(ctx) != f.id.String() {
			t.Errorf("cutoff scope: %+v", args)
		}
		return &workloadCutoffResult{Cutoff: f.cutoff}, nil
	}, activity.RegisterOptions{Name: "slurm/workload_cutoff"})
	env.RegisterActivityWithOptions(func(ctx context.Context, args workloadPollArgs) (*SchedulerWorkload, error) {
		f.schedulerRuns++
		f.polls = append(f.polls, args)
		if args.TenantUUID != f.id || tenantcontext.FromActivityContext(ctx) != f.id.String() || args.Hostname != f.hostname || !args.Cutoff.Equal(f.cutoff) {
			t.Errorf("unexpected poll: %+v", args)
		}
		if f.schedulerRuns <= f.pending {
			return nil, errWorkloadPending
		}
		if f.scheduler.ReadAt == nil && f.scheduler.Reason != "snapshot_unavailable" {
			at := f.cutoff.Add(time.Second)
			f.scheduler.ReadAt = &at
		}
		return f.scheduler, f.schedulerErr
	}, activity.RegisterOptions{Name: "slurm/poll_workload"})
	env.RegisterActivityWithOptions(func(ctx context.Context, args workloadProbeArgs) (*LocalWorkload, error) {
		f.localRuns++
		if args.NodeTarget != f.wantCompute || args.Hostname != f.hostname || args.TenantUUID != f.id || tenantcontext.FromActivityContext(ctx) != f.id.String() {
			t.Errorf("local destination: %+v, want %+v for %s", args, f.wantCompute, workloadTarget)
		}
		return f.local, f.localErr
	}, activity.RegisterOptions{Name: "slurm/inspect_local_workload"})
	return f
}

func (f *inspectionFixture) inspect(ctx workflow.Context) (*NodeWorkload, error) {
	return f.sm.InspectNodeWorkload(tenantcontext.WithTenantUUID(ctx, f.id.String()), f.hostname)
}

func (f *inspectionFixture) run(t *testing.T) *NodeWorkload {
	t.Helper()
	f.env.ExecuteWorkflow(f.inspect)
	return f.result(t)
}

func (f *inspectionFixture) result(t *testing.T) *NodeWorkload {
	t.Helper()
	if err := f.env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result NodeWorkload
	if err := f.env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	return &result
}

func TestInspectNodeWorkloadDoesNotQueryController(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget, "node02")
	s := twoNodeScheduler()
	s.jobs = slurmList("jobs", assignedJob(42, "node02", "RUNNING"))
	run := s.runner(t, s.responses(t))
	readers := []struct {
		host, want string
		f          *inspectionFixture
	}{
		{workloadTarget, "CLEAR", newInspection(t)},
		{"node02", "BUSY", newInspection(t)},
		{workloadTarget, "CLEAR", newInspection(t)},
	}
	var waiting, running sync.WaitGroup
	waiting.Add(len(readers))
	published := make(chan struct{})
	for _, r := range readers {
		f := r.f
		f.hostname, f.wantCompute.Host, f.registry.Nodes[1].Hostname = r.host, r.host, r.host
		f.env.RegisterActivityWithOptions(d.workloadCutoff, activity.RegisterOptions{Name: "slurm/workload_cutoff", DisableAlreadyRegisteredCheck: true})
		ready := sync.OnceFunc(waiting.Done)
		poll := func(ctx context.Context, args workloadPollArgs) (*SchedulerWorkload, error) {
			// Each Temporal test clock can exhaust its retries before the other inspections start.
			attempt := activity.GetInfo(ctx).Attempt
			if attempt == 2 {
				ready()
				<-published
			}
			f.polls = append(f.polls, args)
			result, err := d.pollWorkload(ctx, args)
			if attempt == 1 && !errors.Is(err, errWorkloadPending) {
				t.Errorf("%s: first poll = %+v, %v, want pending", r.host, result, err)
			}
			return result, err
		}
		f.env.RegisterActivityWithOptions(poll, activity.RegisterOptions{Name: "slurm/poll_workload", DisableAlreadyRegisteredCheck: true})
		running.Go(func() {
			defer ready() // An early exit must not strand the other inspections.
			f.env.ExecuteWorkflow(f.inspect)
		})
	}
	waiting.Wait()
	err := d.collectWorkload(d.ctx, d.id, run)
	close(published)
	running.Wait()
	if err != nil {
		t.Fatal(err)
	}
	at := d.marker(t)
	for _, r := range readers {
		f := r.f
		got := f.result(t)
		if len(f.polls) != 2 || f.polls[0] != f.polls[1] || f.polls[0].Hostname != r.host || !at.After(f.polls[0].Cutoff) {
			t.Fatalf("%s: expected one retry across publication at %v, got %+v", r.host, at, f.polls)
		}
		if got.Status != r.want || got.Scheduler.ReadAt == nil || !got.Scheduler.ReadAt.Equal(at) {
			t.Fatalf("%s: got %s with %+v, want %s at %v", r.host, got.Status, got.Scheduler, r.want, at)
		}
		if f.localRuns != 1 || len(f.registry.lookups) != 1 || !slices.Equal(f.registry.lookups[0].ExactHostnamesFilter, []string{r.host}) {
			t.Fatalf("%s: local probes = %d, registry lookups = %+v", r.host, f.localRuns, f.registry.lookups)
		}
	}
	if len(s.commands) != 3 {
		t.Fatalf("expected just the shared refresh: %v", s.commands)
	}
}

func TestInspectNodeWorkloadSummary(t *testing.T) {
	for _, pair := range []struct{ scheduler, local, want string }{
		{"BUSY", "BUSY", "BUSY"},
		{"BUSY", "CLEAR", "BUSY"},
		{"BUSY", "UNKNOWN", "BUSY"},
		{"CLEAR", "BUSY", "BUSY"},
		{"CLEAR", "CLEAR", "CLEAR"},
		{"CLEAR", "UNKNOWN", "UNKNOWN"},
		{"UNKNOWN", "BUSY", "BUSY"},
		{"UNKNOWN", "CLEAR", "UNKNOWN"},
		{"UNKNOWN", "UNKNOWN", "UNKNOWN"},
	} {
		got := summarizeWorkload(&SchedulerWorkload{Status: pair.scheduler}, &LocalWorkload{Status: pair.local})
		if got.Status != pair.want || got.Scheduler.Status != pair.scheduler || got.Local.Status != pair.local {
			t.Errorf("summary(%s, %s) = %s, want %s", pair.scheduler, pair.local, got.Status, pair.want)
		}
	}
	f := newInspection(t)
	got := f.run(t)
	if got.Status != "CLEAR" || !got.Local.Empty || f.schedulerRuns != 1 || f.localRuns != 1 {
		t.Fatalf("complete inspection: %+v", got)
	}
}

func TestInspectNodeWorkloadIdentity(t *testing.T) {
	for _, name := range []string{"", "-option", "localhost", "LOCALHOST", "Node[01-02]", "a,b", "node01 ", "a;false", strings.Repeat("a", 254)} {
		f := newInspection(t)
		f.env.ExecuteWorkflow(f.sm.InspectNodeWorkload, name)
		if err := f.env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "hostname") || len(f.registry.lookups) != 0 {
			t.Fatalf("invalid hostname %q: error = %v, lookups = %v", name, err, f.registry.lookups)
		}
	}
	for _, kind := range []string{"missing", "stale", "blank", "multiple", "total zero", "total two", "second row"} {
		f := newInspection(t)
		r := f.registry
		switch kind {
		case "missing":
			r.Nodes = r.Nodes[:1]
		case "stale":
			r.Nodes[1].Sync.Status = noderegistry.SyncStatusStale
		case "blank":
			r.Nodes[1].DatacenterNodeID = " "
		case "multiple", "second row":
			another := *r.Nodes[1]
			another.DatacenterNodeID = "other"
			r.Nodes = append(r.Nodes, &another)
			if kind == "second row" {
				one := 1
				r.total = &one
			}
		case "total zero":
			r.total = new(int)
		case "total two":
			two := 2
			r.total = &two
		}
		f.scheduler = &SchedulerWorkload{Status: "BUSY"}
		got := f.run(t)
		if f.localRuns != 0 || f.schedulerRuns != 1 || got.Local.Status != "UNKNOWN" || got.Local.Reason == "" || got.Status != "BUSY" {
			t.Fatalf("%s: local runs = %d, result = %+v", kind, f.localRuns, got)
		}
		if !slices.ContainsFunc(r.lookups, func(a noderegistry.ListNodesWithFiltersArgs) bool {
			return a.Page == 1 && a.PageSize == 2 && a.SyncStatus == noderegistry.SyncStatusCurrent && slices.Equal(a.ExactHostnamesFilter, []string{workloadTarget})
		}) {
			t.Fatalf("missing exact registry lookup: %+v", r.lookups)
		}
	}
}

func TestInspectNodeWorkloadVerifiedAddresses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		teleport bool
		compute  string
	}{
		{"native SSH", false, "192.0.2.2"},
		{"Teleport", true, workloadTarget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInspectionWithTransport(t, tc.teleport)
			f.registry.Nodes[1].IP = netip.MustParseAddr("192.0.2.2")
			f.wantCompute.Host = tc.compute
			if got := f.run(t); got.Status != "CLEAR" || f.schedulerRuns != 1 || f.localRuns != 1 {
				t.Fatalf("scheduler = %+v, local = %+v", got.Scheduler, got.Local)
			}
		})
	}
}

func TestInspectNodeWorkloadConnectionFailure(t *testing.T) {
	for _, tc := range []struct {
		cause error
		local string
	}{
		{context.DeadlineExceeded, "timeout"},
		{&net.DNSError{IsTimeout: true}, "timeout"},
		{errors.New("invalid timeout setting"), "local_probe_failed"},
	} {
		err := workloadConnectionError(fmt.Errorf("dial example-host: %w", tc.cause))
		failure := temporal.GetDefaultFailureConverter().ErrorToFailure(err)
		if strings.Contains(failure.GetMessage(), "example-host") || failure.GetCause() != nil || len(failure.GetApplicationFailureInfo().GetDetails().GetPayloads()) != 0 {
			t.Errorf("transport details in activity failure: %v", failure)
		}
		f := newInspection(t)
		f.localErr = err
		if got := f.run(t); got.Status != "UNKNOWN" || got.Local.Status != "UNKNOWN" || got.Local.Reason != tc.local || f.localRuns != 1 {
			t.Errorf("local connection (%v): %+v, %+v", tc.cause, got.Scheduler, got.Local)
		}
	}
}

func TestInspectNodeWorkloadProbeDeadline(t *testing.T) {
	for _, expiry := range []enumspb.TimeoutType{enumspb.TIMEOUT_TYPE_SCHEDULE_TO_CLOSE, enumspb.TIMEOUT_TYPE_START_TO_CLOSE} {
		for _, source := range []string{"local", "local without positive"} {
			f := newInspection(t)
			started := 0
			f.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
				if info.ActivityType.Name != "slurm/inspect_local_workload" {
					return
				}
				started++
				if info.StartToCloseTimeout != 2*time.Minute || info.ScheduleToCloseTimeout != 2*time.Minute || info.Attempt != 1 {
					t.Errorf("wrong probe limits: %+v", info)
				}
			})
			f.localErr = temporal.NewTimeoutError(expiry, nil)
			if source == "local" {
				s := idleScheduler()
				s.jobs = slurmList("jobs", jobRow(15, "SUSPENDED"))
				f.scheduler = s.inspect(t, "BUSY", false)
			}
			got := f.run(t)
			if started != 1 {
				t.Fatalf("local activity starts = %d, want one", started)
			} else if got.Local.Status != "UNKNOWN" || got.Local.Reason != "timeout" ||
				source == "local" && (got.Status != "BUSY" || len(got.Scheduler.Jobs) != 1 || got.Scheduler.Jobs[0].JobID != 15 || got.Scheduler.Jobs[0].States[0] != "SUSPENDED") ||
				source != "local" && got.Status != "UNKNOWN" {
				t.Fatalf("local timeout: %+v, %+v", got.Scheduler, got.Local)
			}
		}
	}
	f := newInspection(t)
	f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx, cancel := workflow.WithCancel(ctx)
		cancel()
		_, err := f.sm.InspectNodeWorkload(ctx, workloadTarget)
		return err
	})
	if err := f.env.GetWorkflowError(); !temporal.IsCanceledError(err) || len(f.registry.lookups) != 0 {
		t.Fatalf("caller cancellation: %v, lookups: %+v", err, f.registry.lookups)
	}
}

func payloadBytes(t *testing.T, v any) int {
	t.Helper()
	p, err := converter.GetDefaultDataConverter().ToPayload(v)
	if err != nil {
		t.Fatal(err)
	}
	return len(p.GetData())
}

func TestInspectNodeWorkloadBoundedSteps(t *testing.T) {
	const limit = 512 << 10
	// Measure exactly at the boundary including escaped characters and the
	// omission counter, independently of the distribution of real step IDs.
	for _, delta := range []int{-1, 0, 1} {
		step := &WorkloadStep{JobID: 1, Step: "&"}
		l := &LocalWorkload{Status: "BUSY", Steps: []*WorkloadStep{step}}
		step.Step += strings.Repeat("x", limit-payloadBytes(t, l)+delta)
		var steps workloadDetails[*WorkloadStep]
		steps.add(step, 0)
		steps.finish(l, &l.Steps, &l.OmittedSteps)
		if size := payloadBytes(t, l); size > limit || delta <= 0 && size != limit+delta || (l.OmittedSteps == 1) != (delta > 0) {
			t.Errorf("boundary %+d: result size %d, omitted %d steps", delta, size, l.OmittedSteps)
		}
	}
	const count = 16000
	var local strings.Builder
	local.WriteString("v2\n")
	for i := range count {
		fmt.Fprintf(&local, "%d 0 0\n", i+1)
	}
	for _, label := range []string{"batch", "extern"} {
		r := localResult(t, local.String()+"16001 "+label+" 1\ndone\n")
		if payloadBytes(t, r) > limit || r.OmittedSteps <= 0 || len(r.Steps)+r.OmittedSteps != count+1 || r.Steps[0].JobID != count+1 ||
			label == "batch" && r.Status != "BUSY" || label == "extern" && r.Reason != "extern_only" {
			t.Fatalf("%s: status %s, returned %d steps and omitted %d", label, r.Status, len(r.Steps), r.OmittedSteps)
		}
	}
}

func TestWorkloadSnapshotDecidingDetail(t *testing.T) {
	const count, limit = 500, 512 << 10
	s := idleScheduler()
	rows := make([]string, count+1)
	for i := range count {
		rows[i] = jobRow(i+1, "PENDING")
	}
	rows[count] = jobRow(count+1, "COMPLETED", "COMPLETING")
	s.jobs = slurmList("jobs", rows...)
	if r := s.inspect(t, "UNKNOWN", false); r.Reason != "cleanup_conflict" || len(r.Jobs) == 0 || r.Jobs[0].JobID != count+1 {
		t.Error("inconclusive rows displaced the cleanup conflict that determined the result")
	}

	s = idleScheduler()
	s.nodes = slurmList("nodes", strings.Replace(idleNode, `"tres_used":""`, `"tres_used":"cpu=1,`+strings.Repeat("x", limit)+`"`, 1))
	r := s.inspect(t, "BUSY", false)
	truncated, err := r.Attrs()["truncated"].ToStarValue(nil, "truncated")
	if err != nil || !bool(truncated.Truth()) || r.OmittedJobs != 0 || payloadBytes(t, r) > limit {
		t.Errorf("oversized node detail: truncated=%v, omitted jobs=%d, error=%v", truncated, r.OmittedJobs, err)
	}
}

func TestInspectNodeWorkloadStarlark(t *testing.T) {
	t.Run("populated", func(t *testing.T) {
		f := newInspection(t)
		s := idleScheduler()
		s.jobs = slurmList("jobs", jobRow(9, "RUNNING"))
		f.scheduler = s.inspect(t, "BUSY", false)
		f.scheduler.OmittedJobs = 3
		f.local = localResult(t, "v2\n10 extern 1\ndone\n")
		f.local.OmittedSteps = 4
		f.runStarlark(t, `
def main():
    r = slurm.inspect_node_workload(hostname="node01")
    s, l = r.scheduler, r.local
    if r.status != "BUSY" or s.status != "BUSY" or s.jobs[0].job_id != 9 or s.jobs[0].states != ["RUNNING"]:
        fail("missing job")
    if s.node_states != ["IDLE"] or s.alloc_cpus != 0 or s.alloc_memory != 0 or s.tres_used != "":
        fail("missing allocation")
    if l.status != "UNKNOWN" or l.empty or l.reason != "extern_only" or l.steps[0].job_id != 10 or l.steps[0].step != "extern" or not l.steps[0].populated:
        fail("missing step")
    if not s.truncated or s.omitted_jobs != 3 or not l.truncated or l.omitted_steps != 4:
        fail("missing omissions")
    if type(s.read_at) != "time.time" or hasattr(s, "tracking"):
        fail("expected only the public read time")
    if hasattr(s, "stdout") or hasattr(l, "stderr") or hasattr(s.jobs[0], "comment"):
        fail("unprojected output")
`)
	})

	t.Run("unavailable", func(t *testing.T) {
		f := newInspection(t)
		f.registry.Nodes = nil
		f.scheduler = &SchedulerWorkload{Status: "UNKNOWN", Reason: "snapshot_unavailable"}
		f.runStarlark(t, `
def main():
    r = slurm.inspect_node_workload(hostname="node01")
    s, l = r.scheduler, r.local
    if r.status != "UNKNOWN" or s.status != "UNKNOWN" or l.status != "UNKNOWN" or l.empty:
        fail("unavailable probes must be inconclusive")
    if s.read_at != None or s.alloc_cpus != None or s.alloc_memory != None or s.tres_used != None:
        fail("unavailable allocations must be None")
    if s.node_states != [] or s.jobs != [] or l.steps != []:
        fail("expected empty evidence lists")
`)
	})
	for _, kind := range []string{"partial", "disabled", "timeout", "invalid"} {
		t.Run(kind, func(t *testing.T) {
			f := newInspection(t)
			switch kind {
			case "disabled":
				f.sm.workloadSyncEnabled = false
			case "timeout":
				f.pending = 100
			case "invalid":
				f.scheduler = &SchedulerWorkload{Status: "UNKNOWN", Reason: "snapshot_unavailable"}
			default:
				s := idleScheduler()
				s.jobs = ""
				f.scheduler = s.inspect(t, "UNKNOWN", false)
			}
			f.runStarlark(t, `
def main():
    s = slurm.inspect_node_workload("node01").scheduler
    if s.status != "UNKNOWN" or (s.read_at != None) != (s.reason == "queue_read_failed"):
        fail("unexpected read time")
`)
		})
	}
}

func (f *inspectionFixture) runStarlark(t *testing.T, contents string) {
	t.Helper()
	rt := scriptrt.NewRuntimeWithModules(slogt.New(t), scriptrt.NewModules(
		scriptrt.WithBuiltin(workflows.NewModule(nil)),
		scriptrt.WithModule("slurm", scriptrt.ModuleFunc(f.sm.Doc(), f.sm.ToStarDict, f.sm.StarTypes()...))))
	session, err := rt.LoadScript(&scriptrt.Script{Name: "workload.star", Contents: contents})
	if err != nil {
		t.Fatal(err)
	}
	f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
		main, err := session.GetGlobal("main")
		if err != nil {
			return err
		}
		_, err = session.Execute(main, &scriptrt.Args{}, scriptrt.WithTemporalThreadModifier(tenantcontext.WithTenantUUID(ctx, f.id.String())))
		return err
	})
	if err := f.env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
}
