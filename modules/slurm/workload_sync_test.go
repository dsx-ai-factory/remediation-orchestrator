// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package slurm

import (
	"context"
	"errors"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/neilotoole/slogt"
	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/dsx-ai-factory/remediation-orchestrator/mcs/simcore"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/noderegistry"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/ssh"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/commandtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/temporalutil"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/worker"
)

type syncFixture struct {
	*inspectionFixture
	events                                      []string
	direct, refresh, drains, reservations, byID int
	outcome                                     string
	refreshErr                                  error
	refreshFn                                   func(context.Context, workloadRefreshArgs) (*struct{}, error)
}

func newSyncFixture(t *testing.T) *syncFixture {
	t.Helper()
	return newSyncFixtureWithTransport(t, false)
}

func newSyncFixtureWithTransport(t *testing.T, useTeleport bool) *syncFixture {
	t.Helper()
	f := &syncFixture{inspectionFixture: newInspectionWithTransport(t, useTeleport)}
	sm := newCallbackCandidateTestModule(slurmCallbackCandidatePageSize)
	sm.ssh, sm.noderegistry, sm.command = f.sm.ssh, f.registry, commandtest.NewMockCommandExecutor(nil)
	sm.workloadSyncEnabled, sm.syncEnabled, sm.syncInterval = true, true, time.Minute
	sm.scontrolNodeTag, sm.slurmUpdatesPerSecond = "control-host", 1
	sm.registerWorkloadActivities(worker.NewMockWorker(), "")
	sm.syncClusterDirectFn = temporalutil.NewExecuteActivityFunc[syncClusterDirectArgs, struct{}](
		"slurm", "sync_cluster_direct", nil, temporalutil.Timeout{StartToClose: 5 * time.Minute, ScheduleToClose: 5 * time.Minute})
	sm.recordSeenNodesFromSyncFn = temporalutil.NewExecuteActivityFunc[recordSeenNodesFromSyncArgs, recordSeenNodesFromSyncResult](
		"slurm", "record_seen_nodes_from_sync", nil, temporalutil.DefaultFastTimeout)
	sm.getNodesWithPaginationFn = temporalutil.NewExecuteActivityFunc[getNodesWithPaginationArgs, getNodesWithPaginationResult](
		"slurm", "get_nodes_with_pagination", nil, temporalutil.DefaultFastTimeout)
	sm.writeTopologyToDbFn = temporalutil.NewExecuteActivityFunc[Topology, struct{}]("slurm", "write_topology_to_db", nil, temporalutil.DefaultFastTimeout)
	f.sm = sm
	register := func(name string, fn any) {
		f.env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: "slurm/" + name})
	}
	f.env.RegisterActivityWithOptions(func(_ context.Context, args struct{ DatacenterNodeID string }) (map[string]any, error) {
		f.byID++
		for _, n := range f.registry.Nodes {
			if n.DatacenterNodeID == args.DatacenterNodeID {
				return map[string]any{"DatacenterNode": n}, nil
			}
		}
		return nil, temporal.NewNonRetryableApplicationError("missing node", "missing", nil)
	}, activity.RegisterOptions{Name: "noderegistry/get_node_by_id", DisableAlreadyRegisteredCheck: true})
	register("get_nodes_with_pagination", func(context.Context, getNodesWithPaginationArgs) (*getNodesWithPaginationResult, error) {
		return &getNodesWithPaginationResult{Nodes: &PaginatedNodes{Nodes: []*Node{{NodeID: workloadTarget}}}}, nil
	})
	register("sync_cluster_direct", func(context.Context, syncClusterDirectArgs) (*struct{}, error) {
		f.direct++
		switch f.outcome {
		case "direct error":
			return nil, temporal.NewNonRetryableApplicationError("direct failed", "unavailable", nil)
		case "retry":
			if f.direct == 1 {
				return nil, errors.New("retry direct")
			}
		}
		f.events = append(f.events, "direct")
		return &struct{}{}, nil
	})
	register("record_seen_nodes_from_sync", func(context.Context, recordSeenNodesFromSyncArgs) (*recordSeenNodesFromSyncResult, error) {
		f.events = append(f.events, "seen")
		return &recordSeenNodesFromSyncResult{}, nil
	})
	register("write_topology_to_db", func(context.Context, Topology) (*struct{}, error) {
		f.events = append(f.events, "topology")
		if f.outcome == "topology error" {
			return nil, temporal.NewNonRetryableApplicationError("topology failed", "unavailable", nil)
		}
		return &struct{}{}, nil
	})
	register("get_drained_nodes", func(_ context.Context, args getDrainedNodesArgs) (*getDrainedNodesResult, error) {
		f.drains++
		f.events = append(f.events, "drain")
		var nodes []*Node
		switch f.outcome {
		case "later page":
			if args.AfterNodeID != "" {
				return nil, temporal.NewNonRetryableApplicationError("page failed", "unavailable", nil)
			}
			for range slurmCallbackCandidatePageSize {
				nodes = append(nodes, &Node{NodeID: workloadTarget})
			}
		case "partial", "skip start", "drain start":
			nodes = []*Node{{NodeID: workloadTarget}, {NodeID: "node02"}}
		}
		return &getDrainedNodesResult{Nodes: nodes}, nil
	})
	register("trigger_on_drain_node_callback_batch", func(context.Context, triggerOnDrainNodeCallbackBatchArgs) (*triggerNodeCallbackBatchResult, error) {
		if f.outcome == "partial" {
			return &triggerNodeCallbackBatchResult{FailureCount: 1}, nil
		}
		return &triggerNodeCallbackBatchResult{}, nil
	})
	register("get_reserved_nodes", func(context.Context, getReservedNodesArgs) (*getReservedNodesResult, error) {
		f.reservations++
		f.events = append(f.events, "reserve")
		if f.outcome == "reserve start" {
			return &getReservedNodesResult{NodeReservations: []*NodeReservation{{Node: &Node{NodeID: workloadTarget}}}}, nil
		}
		return &getReservedNodesResult{}, nil
	})
	register("trigger_on_reserve_node_callback_batch", func(context.Context, triggerOnReserveNodeCallbackBatchArgs) (*triggerNodeCallbackBatchResult, error) {
		return &triggerNodeCallbackBatchResult{}, nil
	})
	register("refresh_workload", func(ctx context.Context, args workloadRefreshArgs) (*struct{}, error) {
		f.refresh++
		f.events = append(f.events, "refresh")
		if args.Host != f.wantControl || args.TenantUUID != f.id || args.ControlTag != "control-host" {
			t.Errorf("unexpected control target: %+v", args)
		}
		if f.refreshFn != nil {
			return f.refreshFn(ctx, args)
		}
		return &struct{}{}, f.refreshErr
	})
	return f
}

func (f *syncFixture) runSync(t *testing.T, wantErr string) {
	t.Helper()
	f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return f.sm.syncNodesTableFromSlurm(tenantcontext.WithTenantUUID(ctx, f.id.String()))
	})
	err := f.env.GetWorkflowError()
	if (err == nil) != (wantErr == "") || err != nil && !strings.Contains(err.Error(), wantErr) {
		t.Fatalf("sync error=%v, want %q, events=%v", err, wantErr, f.events)
	}
	if f.localRuns+f.cutoffs+f.schedulerRuns != 0 {
		t.Fatal("sync ran an inspection activity")
	}
}

type schedulerBridge struct {
	queue, inventory, settings atomic.Int32
	failInventory              atomic.Bool
}

func (b *schedulerBridge) HandleCommand(_, cmd string) *simcore.CommandResult {
	switch {
	case strings.Contains(cmd, "squeue --local"):
		b.queue.Add(1)
		return &simcore.CommandResult{Stdout: emptyJobs}
	case strings.Contains(cmd, "show node"):
		b.inventory.Add(1)
		if b.failInventory.Load() {
			return &simcore.CommandResult{Stdout: "private command output", ExitCode: 1}
		}
		return &simcore.CommandResult{Stdout: slurmList("nodes", idleNode)}
	case strings.Contains(cmd, "show config"):
		b.settings.Add(1)
		return &simcore.CommandResult{Stdout: standardConfig}
	default:
		return &simcore.CommandResult{ExitCode: 1}
	}
}

func (d workloadDB) connect(t *testing.T) *schedulerBridge {
	t.Helper()
	host := &schedulerBridge{}
	bridge := simcore.NewSSHBridge(simcore.SSHBridgeConfig{Handler: host, User: "test", Password: "test", Logger: slogt.New(t)})
	addr, err := bridge.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bridge.Stop)
	d.scontrolNodeTag = "control-host"
	d.ssh, err = ssh.NewModule(&ssh.ModuleConfig{
		User: "test", Password: "test", DialAddress: addr, AllowInsecureHostKey: true,
	}, worker.NewMockWorker(), nil, nil, "test")
	if err != nil {
		t.Fatal(err)
	}
	return host
}

func TestWorkloadRefreshQueryBudget(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	host := d.connect(t)
	for _, kind := range []string{"off", "skip", "on"} {
		f := newSyncFixture(t)
		f.sm.workloadSyncEnabled = kind != "off"
		f.sm.skipRealSync = kind == "skip"
		f.refreshFn = d.refreshWorkload
		f.runSync(t, "")
		var want int32
		if kind == "on" {
			want = 1
		}
		if host.queue.Load() != want || host.inventory.Load() != want || host.settings.Load() != want || f.refresh != int(want) {
			t.Fatalf("%s: %v calls, events=%v", kind, host.queue.Load(), f.events)
		}
	}
	d.expect(t, workloadTarget, d.at, d.marker(t), "CLEAR")
}

func TestWorkloadSyncRequiresNoRateLimitGrant(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	host := d.connect(t)
	f := newSyncFixture(t)
	f.sm.disableRateLimiter = false
	f.refreshFn = d.refreshWorkload
	f.runSync(t, "")
	if host.queue.Load() != 1 || !d.marker(t).After(d.at) {
		t.Fatal("no refresh without a grant")
	}
}

func TestWorkloadRefreshFailureStage(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	host := d.connect(t)
	// Membership, the clock read and the publication transaction each acquire
	// one connection. Fail each in turn without exposing the driver error.
	var acquisitions, failAt int
	cfg := d.sa.pool.Config()
	cfg.PrepareConn = func(context.Context, *pgx.Conn) (bool, error) {
		acquisitions++
		if acquisitions == failAt {
			return true, errors.New("private database detail")
		}
		return true, nil
	}
	pool, err := pgxpool.NewWithConfig(d.ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	d.sa.pool = pool
	for _, tc := range []struct {
		acquire int
		want    string
	}{
		{1, "workload membership lookup failed"},
		{2, "workload cutoff read failed"},
		{0, "workload node inventory failed"},
		{3, "workload publication failed"},
	} {
		acquisitions, failAt = 0, tc.acquire
		host.failInventory.Store(tc.acquire == 0)
		f := newSyncFixture(t)
		f.refreshFn = func(ctx context.Context, args workloadRefreshArgs) (*struct{}, error) {
			result, err := d.refreshWorkload(ctx, args)
			failure := temporal.GetDefaultFailureConverter().ErrorToFailure(err)
			if failure.GetMessage() != tc.want || failure.GetCause() != nil || len(failure.GetApplicationFailureInfo().GetDetails().GetPayloads()) != 0 {
				t.Errorf("want only %q in activity failure, got %v", tc.want, failure)
			}
			return result, err
		}
		f.runSync(t, "")
		if f.refresh != 1 {
			t.Fatalf("%s: got %d refresh attempts", tc.want, f.refresh)
		}
	}
}

func TestWorkloadSyncTeleportWithoutCachedID(t *testing.T) {
	f := newSyncFixtureWithTransport(t, true)
	f.registry.Nodes[0].IP = netip.MustParseAddr("192.0.2.1")
	f.runSync(t, "")
	if f.refresh != 1 || f.byID != 1 {
		t.Fatalf("control host lookups by ID = %d, events = %v", f.byID, f.events)
	}
}

func TestWorkloadSyncControlHost(t *testing.T) {
	for _, problem := range []string{"untagged", "stale", "no datacenter ID", "no address", "blank tag", "wrong tenant", "valid"} {
		f := newSyncFixture(t)
		n := f.registry.Nodes[0]
		f.registry.Nodes[1].Identifiers = map[string]*noderegistry.SystemNodeIdentifier{
			"slurm": {SystemNodeID: workloadTarget},
		}
		switch problem {
		case "untagged":
			n.Tags = nil
		case "stale":
			n.Sync.Status = noderegistry.SyncStatusStale
		case "blank tag":
			f.sm.scontrolNodeTag = " "
		case "wrong tenant":
			n.TenantUUID = uuid.New()
		case "valid":
			n.IP = netip.MustParseAddr("192.0.2.1")
			f.wantControl = n.IP.String()
			f.registry.Nodes = append(f.registry.Nodes, &noderegistry.DatacenterNode{
				TenantUUID: f.id, Hostname: n.Hostname, DatacenterNodeID: "other", Version: 2, Sync: n.Sync,
			})
		default:
			f.registry.beforeLookup = func(_ workflow.Context, args noderegistry.ListNodesWithFiltersArgs) error {
				if args.PageSize == 1 {
					if problem == "no datacenter ID" {
						n.DatacenterNodeID = " "
					} else {
						n.Hostname = ""
					}
				}
				return nil
			}
		}
		f.runSync(t, "")
		if f.direct != 1 || f.byID != 1 || (f.refresh == 1) != (problem == "valid") {
			t.Fatalf("%s: by ID = %d, events=%v", problem, f.byID, f.events)
		}
		if problem == "valid" {
			want := f.sm.scontrolHostFilters()
			want.PageSize = 1
			if got := f.registry.lookups; len(got) != 2 || !reflect.DeepEqual(got[1], want) {
				t.Fatalf("control host lookups = %+v, want refresh filters %+v", got, want)
			}
		}
	}
}

func TestWorkloadSyncCallbackOutcomes(t *testing.T) {
	for _, tc := range []struct {
		outcome, err     string
		refresh, reserve int
	}{
		{"none", "", 1, 1},
		{"skip start", "", 1, 1},
		{"topology error", "", 1, 1},
		{"partial", "failed to trigger on_drain_node callbacks for 1 nodes", 1, 0},
		{"later page", "page failed", 1, 0},
		{"direct error", "direct failed", 0, 0},
	} {
		f := newSyncFixture(t)
		f.outcome, f.refreshErr = tc.outcome, errors.New("optional failure")
		f.sm.topologyEnabled = tc.outcome == "topology error"
		f.runSync(t, tc.err)
		if f.refresh != tc.refresh || f.reservations != tc.reserve {
			t.Fatalf("%s: %v", tc.outcome, f.events)
		}
	}
	for _, kind := range []string{"drain", "reserve"} {
		f := newSyncFixture(t)
		f.outcome = kind + " start"
		f.env.OnActivity("slurm/trigger_on_"+kind+"_node_callback_batch", mock.Anything, mock.Anything).
			After(3*time.Minute).Return(&triggerNodeCallbackBatchResult{}, nil).Once()
		f.env.RegisterDelayedCallback(func() {
			if len(f.registry.lookups) != 1 || f.refresh != 0 {
				t.Errorf("optional work before dispatch returned: %v", f.events)
			}
		}, 2*time.Minute)
		start := f.env.Now()
		f.runSync(t, "")
		f.env.AssertExpectations(t)
		if f.refresh != 1 || f.env.Now().Sub(start) != 3*time.Minute {
			t.Fatalf("dispatch wait: %+v", f.events)
		}
	}
}

func TestWorkloadRefreshAndInspectionOrder(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	f := newSyncFixture(t)
	f.sm.topologyEnabled = true
	s := idleScheduler()
	f.refreshFn = func(ctx context.Context, args workloadRefreshArgs) (*struct{}, error) {
		run := s.runner(t, s.responses(t))
		err := d.collectWorkload(ctx, args.TenantUUID, run)
		return &struct{}{}, err
	}
	f.runSync(t, "")
	if !slices.Equal(f.events, []string{"direct", "seen", "topology", "drain", "reserve", "refresh"}) || len(s.commands) != 3 {
		t.Fatalf("order=%v commands=%v", f.events, s.commands)
	}
	at := d.marker(t)
	d.expect(t, workloadTarget, at.Add(-time.Microsecond), at, "CLEAR")
	d.expect(t, workloadTarget, at, time.Time{}, "pending")
	d.expect(t, workloadTarget, at.Add(time.Microsecond), time.Time{}, "pending")
}

func TestWorkloadRefreshSharedDeadline(t *testing.T) {
	for _, tc := range []struct{ interval, lookup, budget time.Duration }{
		{15 * time.Second, time.Minute, 15 * time.Second}, {2 * time.Minute, 100 * time.Second, 2 * time.Minute}, {5 * time.Minute, 0, 2 * time.Minute},
	} {
		f := newSyncFixture(t)
		f.sm.syncInterval = tc.interval
		f.registry.beforeLookup = func(ctx workflow.Context, args noderegistry.ListNodesWithFiltersArgs) error {
			if args.PageSize == 1 && tc.lookup > 0 {
				return workflow.NewTimer(ctx, tc.lookup).Get(ctx, nil)
			}
			return nil
		}
		refreshes := 0
		f.env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
			if info.ActivityType.Name == "slurm/refresh_workload" {
				refreshes++
				if info.ScheduleToCloseTimeout != tc.budget-tc.lookup || info.StartToCloseTimeout != tc.budget-tc.lookup {
					t.Errorf("budget reset: %+v", info)
				}
			}
		})
		f.env.OnActivity("slurm/refresh_workload", mock.Anything, mock.Anything).After(4*time.Minute).Return(&struct{}{}, nil)
		start := f.env.Now()
		f.runSync(t, "")
		if elapsed := f.env.Now().Sub(start); elapsed != tc.budget || (refreshes == 1) != (tc.lookup < tc.budget) {
			t.Fatalf("interval=%s, elapsed=%s, refreshes=%d", tc.interval, elapsed, refreshes)
		}
	}
	f := newSyncFixture(t)
	f.env.OnActivity("slurm/refresh_workload", mock.Anything, mock.Anything).After(time.Minute).Return(&struct{}{}, nil)
	f.env.RegisterDelayedCallback(f.env.CancelWorkflow, time.Second)
	f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
		return f.sm.syncNodesTableFromSlurm(tenantcontext.WithTenantUUID(ctx, f.id.String()))
	})
	if !temporal.IsCanceledError(f.env.GetWorkflowError()) {
		t.Fatalf("lost cancellation: %v", f.env.GetWorkflowError())
	}
}

func TestWorkloadRefreshOneAttemptPerSyncAttempt(t *testing.T) {
	f := newSyncFixture(t)
	f.outcome, f.refreshErr = "retry", errors.New("retryable SSH error")
	f.runSync(t, "")
	if f.direct != 2 || f.drains != 1 || f.refresh != 1 {
		t.Fatalf("direct activity retry: direct=%d, events=%v", f.direct, f.events)
	}

	// The SDK test environment applies workflow retries to child workflows.
	f = newSyncFixture(t)
	f.outcome, f.refreshErr = "partial", errors.New("retryable write error")
	action := f.sm.ScheduleSpecs("queue")[0].Action.(*client.ScheduleWorkflowAction)
	f.env.RegisterWorkflowWithOptions(f.sm.syncNodesTableFromSlurm, workflow.RegisterOptions{Name: SyncSlurmDBWorkflowName})
	f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = tenantcontext.WithTenantUUID(ctx, f.id.String())
		ctx = workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{RetryPolicy: action.RetryPolicy})
		return workflow.ExecuteChildWorkflow(ctx, SyncSlurmDBWorkflowName).Get(ctx, nil)
	})
	attempts := int(action.RetryPolicy.MaximumAttempts)
	if err := f.env.GetWorkflowError(); err == nil || !strings.Contains(err.Error(), "failed to trigger") ||
		attempts < 2 || f.direct != attempts || f.drains != attempts || f.refresh != attempts {
		t.Fatalf("workflow retries: err=%v, want %d attempts, events=%v", err, attempts, f.events)
	}
}

func TestWorkloadRefreshTenant(t *testing.T) {
	for _, scope := range []string{"", "bad", uuid.Nil.String(), "conflict", "named"} {
		f := newSyncFixture(t)
		if scope == "named" {
			f.id = uuid.New()
			f.registry.Nodes[0].TenantUUID = f.id
			scope = f.id.String()
		}
		f.env.ExecuteWorkflow(func(ctx workflow.Context) error {
			if scope == "conflict" {
				ctx = identity.WithIdentityInWorkflow(tenantcontext.WithTenantUUID(ctx, f.id.String()), conflictingWorkloadIdentity())
			} else if scope != "" {
				ctx = tenantcontext.WithTenantUUID(ctx, scope)
			}
			return f.sm.syncNodesTableFromSlurm(ctx)
		})
		if err := f.env.GetWorkflowError(); err != nil || f.direct != 1 || (f.refresh == 1) != (scope == f.id.String()) {
			t.Fatalf("scope=%s, events=%v error=%v", scope, f.events, err)
		}
	}
}

func TestWorkloadRefreshChecksDispatchConfig(t *testing.T) {
	d := newWorkloadDB(t, workloadTarget)
	host := d.connect(t)
	for _, kind := range []string{"off", "new tag", "no tenant", "conflict", "matching"} {
		f := newSyncFixture(t)
		d.workloadSyncEnabled, d.scontrolNodeTag = kind != "off", "control-host"
		if kind == "new tag" {
			d.scontrolNodeTag = "new"
		}
		d.syncInterval = time.Hour
		f.refreshFn = func(ctx context.Context, args workloadRefreshArgs) (*struct{}, error) {
			switch kind {
			case "no tenant":
				ctx = tenantcontext.WithTenantUUIDInContext(ctx, "")
			case "conflict":
				ctx = identity.WithIdentity(ctx, conflictingWorkloadIdentity())
			}
			return d.refreshWorkload(ctx, args)
		}
		f.runSync(t, "")
		if f.refresh != 1 || (host.queue.Load() == 1) != (kind == "matching") {
			t.Fatalf("%s: queue=%d attempts=%d", kind, host.queue.Load(), f.refresh)
		}
	}
}
