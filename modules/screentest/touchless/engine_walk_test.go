// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Tests for the fleet walk's role-occupancy scan
package touchless

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/history"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline"
	"github.com/dsx-ai-factory/remediation-orchestrator/modules/screentest/pipeline/pipelinetest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

// vocabulary tripwire, scan side: the occupant split meets every role class
// deliberately — testing roles apart, both failure classes and graduation
// targets marked handoffs (their occupants belong to their owner) — and a
// class the switch does not know is refused, never silently bucketed
func TestScanRoleOccupantsMeetsEveryRoleClass(t *testing.T) {
	// each class's deliberate destination in the split; a listed class with
	// no entry here reddens the tripwire by name
	handoffByClass := map[roleClass]bool{
		roleClassTesting:          false,
		roleClassAwaitedFailure:   true,
		roleClassUnhealthyFailure: true,
		roleClassGraduationTarget: true,
	}
	roles := map[string]role{"screening": {class: roleClassTesting}}
	members := map[string][]string{"screening": {"n-given"}}
	for _, class := range allRoleClasses {
		if _, asserted := handoffByClass[class]; !asserted {
			t.Fatalf("class %s has no asserted destination in the occupant split; declare its bucket here", class)
		}
		record := role{class: class}
		if class == roleClassAwaitedFailure {
			record.wait = time.Hour
		}
		roles["role-"+string(class)] = record
		members["role-"+string(class)] = []string{"n-" + string(class)}
	}
	spec := &pipelineSpec{Name: "e2e", roles: roles}
	roleByHostname, handoffByHostname, err := scanRoleOccupants(spec, "screening", members)
	if err != nil {
		t.Fatalf("scanRoleOccupants: %v", err)
	}
	if _, scanned := roleByHostname["n-given"]; scanned {
		t.Errorf("occupants = %v, want the given role's occupant excluded", roleByHostname)
	}
	for _, class := range allRoleClasses {
		hostname := "n-" + string(class)
		if got := roleByHostname[hostname]; got != "role-"+string(class) {
			t.Errorf("class %s: occupant scanned as %q, want role %q", class, got, "role-"+string(class))
		}
		if handoffByHostname[hostname] != handoffByClass[class] {
			t.Errorf("class %s: handoff = %v, want %v", class, handoffByHostname[hostname], handoffByClass[class])
		}
	}
	spec.roles["limbo"] = role{class: "renamed"}
	if _, _, err := scanRoleOccupants(spec, "screening", members); err == nil || !strings.Contains(err.Error(), `"limbo"`) {
		t.Errorf("err = %v, want the unknown class refused by name", err)
	}
}

// the walk's supersession rule: owed is the successor of the furthest settled
// pass, so a later pass carries a node past an earlier phase's exhaustion —
// the operator lever behind a tagged manual launch of the next phase
func TestOwedPhaseSupersession(t *testing.T) {
	tests := []struct {
		name            string
		statuses        map[string]nodeTestStatus
		wantPhase       pipeline.PhaseType
		wantDisposition disposition
		wantGraduated   bool
		wantRunning     bool
	}{
		{
			name: "later pass supersedes earlier exhaustion",
			statuses: map[string]nodeTestStatus{
				"st/snst": {LatestEvent: EventFailed, NumberOfRuns: 2},
				"st/mnst": {LatestEvent: EventPassed, NumberOfRuns: 1},
			},
			wantPhase: "WLST", wantDisposition: dispositionFirstLaunch,
		},
		{
			name: "terminal pass graduates past a dead middle phase",
			statuses: map[string]nodeTestStatus{
				"st/mnst": {LatestEvent: EventFailed, NumberOfRuns: 2},
				"st/wlst": {LatestEvent: EventPassed, NumberOfRuns: 1},
			},
			wantGraduated: true,
		},
		{
			name: "unsuperseded exhaustion is still owed where it settled",
			statuses: map[string]nodeTestStatus{
				"st/snst": {LatestEvent: EventPassed, NumberOfRuns: 1},
				"st/mnst": {LatestEvent: EventFailed, NumberOfRuns: 2},
			},
			wantPhase: "MNST", wantDisposition: dispositionSettledExhausted,
		},
		{
			name: "no pass anywhere owes the entry phase",
			statuses: map[string]nodeTestStatus{
				"st/snst": {LatestEvent: EventUnknown, NumberOfRuns: 1},
			},
			wantPhase: "SNST", wantDisposition: dispositionRelaunch,
		},
		{
			name: "a run behind the owed phase still reads as running anywhere",
			statuses: map[string]nodeTestStatus{
				"st/snst": {LatestEvent: EventRunning, NumberOfRuns: 1},
				"st/mnst": {LatestEvent: EventPassed, NumberOfRuns: 1},
			},
			wantPhase: "WLST", wantDisposition: dispositionFirstLaunch, wantRunning: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := newFakeCluster()
			for test, status := range tt.statuses {
				cluster.withTestStatus(test, "d-n1", status)
			}
			cluster.nodeIDs["n1"] = "d-n1"
			module := New(cluster.deps())
			spec, err := module.resolveSpec(engineThreePhaseDict())
			if err != nil {
				t.Fatalf("resolveSpec: %v", err)
			}
			owed := walkedOne(t, module, mustTick(t, module, spec), NodeRef{Hostname: "n1", DatacenterNodeID: "d-n1"})
			if owed.Graduated != tt.wantGraduated {
				t.Fatalf("graduated = %v, want %v", owed.Graduated, tt.wantGraduated)
			}
			if !tt.wantGraduated && (owed.Phase.Name != tt.wantPhase || owed.Snapshot.Disposition != tt.wantDisposition) {
				t.Errorf("owed = %s/%s, want %s/%s", owed.Phase.Name, owed.Snapshot.Disposition, tt.wantPhase, tt.wantDisposition)
			}
			if owed.RunningAnywhere != tt.wantRunning {
				t.Errorf("running anywhere = %v, want %v", owed.RunningAnywhere, tt.wantRunning)
			}
		})
	}
}

// a node's own settlement at a phase carries it past that phase too; only a
// later phase's settlement passes it on, or every pass would leave its own
// cohort the tick it settles
func TestPassedOnExcludesTheNodesOwnSettlement(t *testing.T) {
	module := New(newFakeCluster().deps())
	spec, err := module.resolveSpec(engineThreePhaseDict())
	if err != nil {
		t.Fatalf("resolveSpec: %v", err)
	}
	phase := func(name pipeline.PhaseType) phaseSpec {
		found, err := spec.phaseByName(name)
		if err != nil {
			t.Fatalf("phaseByName: %v", err)
		}
		return found
	}
	fresh := nodePhaseSnapshot{Disposition: dispositionFirstLaunch}
	walked := map[string]owedWork{
		"passedSNST": {Phase: phase("MNST"), Snapshot: fresh},
		"passedMNST": {Phase: phase("WLST"), Snapshot: fresh},
		"graduated":  {Graduated: true},
	}
	for _, tt := range []struct {
		phase pipeline.PhaseType
		want  map[string]bool
	}{
		{"SNST", map[string]bool{"passedSNST": false, "passedMNST": true, "graduated": true}},
		{"MNST", map[string]bool{"passedSNST": false, "passedMNST": false, "graduated": true}},
		{"WLST", map[string]bool{"passedSNST": false, "passedMNST": false, "graduated": false}},
	} {
		judged := phase(tt.phase)
		for hostname, want := range tt.want {
			member := memberFacts{Walk: walked[hostname], Located: &role{name: judged.Role}}
			if got := member.passedOn(spec, judged); got != want {
				t.Errorf("passed with group at %s for %s = %v, want %v", tt.phase, hostname, got, want)
			}
		}
	}
}

// the credit arm of the walk: a credited settlement advances the node the way
// a pass does — it owes the successor, and a terminal credit graduates
func TestOwedPhaseCreditedSettlement(t *testing.T) {
	failedAt := time.Unix(1000, 0)
	tests := []struct {
		name            string
		statuses        map[string]nodeTestStatus
		remediation     map[string]remediationEvents
		wantPhase       pipeline.PhaseType
		wantDisposition disposition
		wantGraduated   bool
	}{
		{
			name: "credited entry phase owes its successor",
			statuses: map[string]nodeTestStatus{
				"st/snst": {LatestEvent: EventFailed, LastEventAt: failedAt, NumberOfRuns: 2},
			},
			remediation: map[string]remediationEvents{"n1": {ExitedAt: failedAt.Add(time.Hour)}},
			wantPhase:   "MNST", wantDisposition: dispositionFirstLaunch,
		},
		{
			name: "an uncredited exhaustion is still owed where it settled",
			statuses: map[string]nodeTestStatus{
				"st/snst": {LatestEvent: EventFailed, NumberOfRuns: 2},
			},
			wantPhase: "SNST", wantDisposition: dispositionSettledExhausted,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cluster := newFakeCluster()
			for test, status := range tt.statuses {
				cluster.withTestStatus(test, "d-n1", status)
			}
			cluster.remediationByHostname = tt.remediation
			cluster.nodeIDs["n1"] = "d-n1"
			module := New(cluster.deps())
			spec, err := module.resolveSpec(engineCreditDict())
			if err != nil {
				t.Fatalf("resolveSpec: %v", err)
			}
			owed := walkedOne(t, module, mustTick(t, module, spec), NodeRef{Hostname: "n1", DatacenterNodeID: "d-n1"})
			if owed.Graduated != tt.wantGraduated {
				t.Fatalf("graduated = %v, want %v", owed.Graduated, tt.wantGraduated)
			}
			if !tt.wantGraduated && (owed.Phase.Name != tt.wantPhase || owed.Snapshot.Disposition != tt.wantDisposition) {
				t.Errorf("owed = %s/%s, want %s/%s", owed.Phase.Name, owed.Snapshot.Disposition, tt.wantPhase, tt.wantDisposition)
			}
		})
	}
}

// The tick re-derives owed work from effective evidence. Drive the same compact
// status read over real pre-reset passes so a stale downstream pass would
// visibly carry the host past the requested phase.
func TestNextTickAfterResetFromPhase(t *testing.T) {
	t.Parallel()
	pool := dbtest.NewMaestroTestDB(t)
	tenant := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.String())
	scope := liveScope(t).Scope()
	at := time.Now().UTC().Truncate(time.Microsecond)
	raw := engineThreePhaseDict()

	seedPass := func(workflow string, orchestrationID int, occurredAt time.Time) {
		t.Helper()
		runID := uuid.NewString()
		_, err := pool.Exec(ctx, `INSERT INTO screentest_runs
			(tenant_uuid,workflow_id,run_id,script_name,entrypoint_name,node_selection,max_parallel_tests,requested_by,created_at,updated_at)
			VALUES (@tenant_uuid, @run_id, @run_id, 'st', @workflow, '{}', 1, 'tester', @run_created_at, @run_created_at)`, pgx.NamedArgs{
			"tenant_uuid":    tenant,
			"run_id":         runID,
			"workflow":       workflow,
			"run_created_at": at,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `INSERT INTO screentest_history
			(tenant_uuid,occurred_at,orchestration_id,phase_number,group_id,datacenter_node_id,entity_type,test_kind,event_type,workflow_id,run_id)
			SELECT @tenant_uuid, @event_occurred_at, @orchestration_id, 1, 'g', node, 'group', @workflow, 'PASSED', @run_id, @run_id
			FROM unnest(ARRAY['d1','peer']) AS node`, pgx.NamedArgs{
			"tenant_uuid":       tenant,
			"event_occurred_at": occurredAt,
			"orchestration_id":  orchestrationID,
			"workflow":          workflow,
			"run_id":            runID,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	seedPass("screen_test_snst", 1, at)
	seedPass("screen_test_mnst", 2, at)
	seedPass("screen_test_wlst", 3, at)

	statusesFor := func(workflow string) map[string]*history.NodeScreenTestStatus {
		t.Helper()
		statuses, err := history.GetScreenTestStatusesByDatacenterNodeIDs(ctx, pool, "st", workflow, []string{"d1", "peer"}, nil, 0, true, scope.ScriptName, scope.EntrypointName, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return statuses
	}
	evidenceCluster := func() *fakeCluster {
		t.Helper()
		cluster := newFakeCluster().withRole("screening", "h1").withRole("healthy", "peer")
		cluster.nodeIDs["h1"] = "d1"
		cluster.nodeIDs["peer"] = "peer"
		for _, host := range []string{"h1", "peer"} {
			cluster.groups[host], cluster.racks[host] = "d", "r1"
			cluster.participation = append(cluster.participation, runParticipant{
				NodeRef: NodeRef{Hostname: host, DatacenterNodeID: cluster.nodeIDs[host], Domain: "d", Rack: "r1"}, LastActiveAt: at,
			})
		}
		for _, name := range []string{"snst", "mnst", "wlst"} {
			for id, status := range statusesFor("screen_test_" + name) {
				cluster.withTestStatus("st/"+name, id, nodeTestStatus{LatestEvent: status.EventType, NumberOfRuns: status.NumberOfRuns})
			}
		}
		return cluster
	}
	owed := func() owedWork {
		t.Helper()
		cluster := evidenceCluster()
		module := New(cluster.deps())
		spec, err := module.resolveSpec(raw)
		if err != nil {
			t.Fatal(err)
		}
		return walkedOne(t, module, mustTick(t, module, spec), NodeRef{Hostname: "h1", DatacenterNodeID: "d1"})
	}
	if !owed().Graduated {
		t.Fatal("expected host with all passes to have graduated")
	}
	pipelinetest.SeedRegisteredPipeline(t, ctx, pool, scope, pipeline.E2ETouchlessPipelineTag, []pipeline.SpecPhase{
		{Name: pipeline.PhaseSNST, ScopeLevel: pipeline.ScopeLevelDomain},
		{Name: pipeline.PhaseMNST, ScopeLevel: pipeline.ScopeLevelDomain},
		{Name: pipeline.PhaseWLST, ScopeLevel: pipeline.ScopeLevelDomain},
	})
	rows, err := pool.Query(ctx, `INSERT INTO script_workflow_runs
		(tenant_uuid, workflow_id, run_id, script_name, script_sha256, started_at, status, indexed_by_version)
		VALUES (@tenant, 'tick', 'run', @script, 'sha', NOW(), 'COMPLETED', 1) RETURNING id`, pgx.NamedArgs{"tenant": tenant, "script": scope.ScriptName})
	if err != nil {
		t.Fatal(err)
	}
	workflowRunID, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	run, err := pipeline.GetOrCreatePipelineRun(ctx, pool, pipeline.GetOrCreatePipelineRunArgs{Scope: scope, ScriptWorkflowRunID: workflowRunID})
	if err != nil {
		t.Fatal(err)
	}
	enqueue := func(phase pipeline.PhaseType) *pipeline.Request {
		t.Helper()
		args, encodeErr := (pipeline.EnqueuePhaseResetArgs{
			RequestID: uuid.New(), Scope: scope, Pipeline: pipeline.E2ETouchlessPipelineTag, Phase: phase, RequestedBy: "operator",
			Domains: []pipeline.PhaseResetDomain{{Name: "d", Total: 2, Targets: []pipeline.PhaseResetTarget{{Hostname: "h1", DatacenterNodeID: "d1"}}}},
		}).RequestArgs()
		if encodeErr != nil {
			t.Fatal(encodeErr)
		}
		queued, enqueueErr := pipeline.EnqueueRequest(ctx, pool, args)
		if enqueueErr != nil {
			t.Fatal(enqueueErr)
		}
		return queued
	}
	failedRequest := enqueue("REMOVED")
	request := enqueue(pipeline.PhaseMNST)
	resetAt := request.RequestedAt
	seedPass("screen_test_mnst", 4, resetAt.Add(-time.Microsecond))
	queuedCluster := evidenceCluster()
	queuedCluster.processRequests = func(args pipeline.ProcessPendingPipelineRequestsArgs) error {
		args.RunID = run.ID
		_, processErr := pipeline.NewActivities(pool, nil, nil).ProcessPendingPipelineRequests(ctx, args)
		if processErr == nil {
			queuedCluster.statusesByTest = evidenceCluster().statusesByTest
		}
		return processErr
	}
	queuedModule := New(queuedCluster.deps())
	tickSpec, err := queuedModule.resolveSpec(raw)
	if err != nil {
		t.Fatal(err)
	}
	tick := mustTick(t, queuedModule, tickSpec)
	if got := walkedOne(t, queuedModule, tick, NodeRef{Hostname: "h1", DatacenterNodeID: "d1"}); got.Graduated || got.Phase.Name != "MNST" || got.Snapshot.Disposition != dispositionFirstLaunch {
		t.Fatalf("after reset: %+v", got)
	}
	failed, err := pipeline.GetRequest(ctx, pool, failedRequest.RequestID)
	if err != nil || failed.Status != pipeline.RequestStatusFailed {
		t.Fatalf("failed request = %+v, %v", failed, err)
	}
	stored, err := pipeline.GetRequest(ctx, pool, request.RequestID)
	if err != nil || stored.Status != pipeline.RequestStatusApplied {
		t.Fatalf("request = %+v, %v", stored, err)
	}
	for _, tc := range []struct {
		name, unit, group string
		minNodes          int
	}{
		{"rack below quorum", "rack", "r1", 2},
		{"domain below quorum", "domain", "d", 2},
		{"rack meets quorum", "rack", "r1", 1},
		{"domain meets quorum", "domain", "d", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := engineThreePhaseDict()
			mnst := root["phases"].([]any)[1].(map[string]any)
			mnst["grouping"] = map[string]any{"unit": tc.unit}
			mnst["launch"] = map[string]any{"unit": tc.unit}
			mnst["min_nodes"] = tc.minNodes
			cluster := evidenceCluster()
			result, err := runPipelineDict(New(cluster.deps()), nil, root, liveScope(t), false)
			if err != nil || len(result.PhaseErrors) != 0 {
				t.Fatalf("runPipeline: result=%+v, err=%v", result, err)
			}
			if tc.minNodes == 1 {
				if got := cluster.launchRequests; len(got) != 1 || got[0].Phase != "MNST" || got[0].Group != tc.group ||
					len(got[0].Nodes) != 1 || got[0].Nodes[0].Hostname != "h1" {
					t.Errorf("launch requests = %+v, want MNST for h1 alone in %s", got, tc.group)
				}
				return
			}
			if len(cluster.launchRequests) != 0 {
				t.Errorf("launch requests = %+v, want none below quorum", cluster.launchRequests)
			}
			assertOneNoticePerIssue(t, cluster.sentConditions, "MNST", "h1")
			for _, c := range cluster.sentConditions {
				if c.Kind == conditionGroupNeedsReview && !c.Clearing() && (c.Group != tc.group || len(c.Hostnames) != 1) {
					t.Errorf("review = %+v, want only h1 in %s", c, tc.group)
				}
			}
		})
	}

	seedPass("screen_test_mnst", 5, resetAt)
	statuses := statusesFor("screen_test_mnst")
	if got := statuses["d1"]; got == nil || got.NumberOfRuns != 1 || !got.OccurredAt.Equal(resetAt) {
		t.Errorf("selected host MNST status = %+v, want only the pass at the cutoff", got)
	}
	if got := statuses["peer"]; got == nil || got.NumberOfRuns != 3 {
		t.Errorf("unselected host MNST status = %+v, want all passes", got)
	}
	if got := statusesFor("screen_test_snst")["d1"]; got == nil || got.NumberOfRuns != 1 {
		t.Errorf("selected host SNST status = %+v, want the pre-reset pass", got)
	}

	seedPass("screen_test_mnst", 6, resetAt.Add(2*time.Minute))
	if got := statusesFor("screen_test_mnst")["d1"]; got == nil || got.NumberOfRuns != 2 {
		t.Errorf("post-request pass lost: %+v", got)
	}
}
