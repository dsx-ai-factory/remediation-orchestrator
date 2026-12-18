// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/identity"
)

const runningResetSpec = `{
 "suites":{"m":{"script_name":"test.star","workflow_name":"mnst"},
 "e":{"script_name":"test.star","workflow_name":"extra"},
 "r":{"script_name":"test.star","workflow_name":"mrst"}},
 "phases":[{"name":"MRST","suite":"r"},{"name":"MNST","suite":"m","on_pass":{"to":"EXTRA"}},
 {"name":"EXTRA","suite":"e","on_pass":{"to":"MRST"}}]}`

type requestQueue struct {
	ctx    context.Context
	pool   *pgxpool.Pool
	tenant uuid.UUID
	submit EnqueuePhaseResetArgs
	tick   ProcessPendingPipelineRequestsArgs
}

func newRequestQueue(t *testing.T) *requestQueue {
	t.Helper()
	f, args := resetRequestFixture(t)
	tenant := uuid.MustParse(f.tenant)
	run := createPipelineRunWithIdentity(t, f.ctx, f.pool, tenant, "first", args.Scope.ScriptName, args.Scope.EntrypointName)
	return &requestQueue{identity.WithIdentity(f.ctx, identity.ForWorkflow("tick")), f.pool, tenant, args, ProcessPendingPipelineRequestsArgs{Scope: args.Scope, RunID: run.ID, Spec: []byte(runningResetSpec)}}
}

func (q *requestQueue) enqueue(t *testing.T, phase PhaseType) *Request {
	t.Helper()
	args := q.submit
	args.Phase = phase
	args.RequestID = uuid.New()
	r, err := enqueuePhaseReset(q.ctx, q.pool, args)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (q *requestQueue) get(t *testing.T, r *Request) *Request {
	t.Helper()
	got, err := GetRequest(q.ctx, q.pool, r.RequestID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (q *requestQueue) process() error {
	_, err := NewActivities(q.pool, nil, nil).ProcessPendingPipelineRequests(q.ctx, q.tick)
	return err
}

func (q *requestQueue) checkEffects(t *testing.T, r *Request, markers, cutoffs int) {
	t.Helper()
	params := pgx.NamedArgs{"tenant": q.tenant, "at": r.RequestedAt}
	type effects struct {
		Count int
		Actor string
	}
	for table, want := range map[string]int{"screentest_pipeline_node_transitions WHERE created_at=@at AND transition_type='RESET'": markers, "screentest_pipeline_resets WHERE reset_at=@at": cutoffs} {
		rows, err := q.pool.Query(q.ctx, "SELECT count(*) AS count, coalesce(min(created_by),'') AS actor FROM "+table+" AND tenant_uuid=@tenant", params)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByName[effects])
		if err != nil || got.Count != want || (got.Count > 0 && got.Actor != "operator") {
			t.Fatalf("%s: %d rows by %q, want %d: %v", table, got.Count, got.Actor, want, err)
		}
	}
}

func TestProcessPendingPipelineRequests(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	first := q.enqueue(t, PhaseMNST)
	middle := q.enqueue(t, "REMOVED")
	last := q.enqueue(t, PhaseMRST)
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.SetWorkerOptions(worker.Options{BackgroundActivityContext: q.ctx})
	process := NewActivities(q.pool, nil, nil).ProcessPendingPipelineRequests
	env.RegisterActivity(process)
	if _, err := env.ExecuteActivity(process, q.tick); err != nil {
		t.Fatal(err)
	}
	for r, want := range map[*Request][]string{first: {"MNST", "EXTRA", "MRST"}, last: {"MRST"}} {
		got := q.get(t, r)
		var result PhaseResetResult
		if err := json.Unmarshal(got.Result, &result); err != nil {
			t.Fatal(err)
		}
		if got.Status != RequestStatusApplied || got.ProcessedAt == nil || got.ProcessingRunID == nil || *got.ProcessingRunID != q.tick.RunID || !slices.Equal(result.Phases, want) {
			t.Fatal(got)
		}
		q.checkEffects(t, r, 1, len(want))
	}
	got := q.get(t, middle)
	if got.Status != RequestStatusFailed || got.FailureReason == nil || !strings.Contains(*got.FailureReason, "REMOVED") || got.RequestedBy != "operator" || got.Result != nil {
		t.Fatal(got)
	}
	q.checkEffects(t, middle, 0, 0)
}

func TestPhaseResetRequestEvidence(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	r := q.enqueue(t, PhaseMNST)
	seedNodeState(t, q.ctx, q.pool, q.tenant, q.tick.Scope, "one", "MRST", "PASSED", "NONE", r.RequestedAt.Add(time.Minute))
	if err := q.process(); err != nil {
		t.Fatal(err)
	}
	state, err := GetNodeState(q.ctx, q.pool, "one", q.tick.Scope)
	if err != nil || state.CurrentPhase != "MRST" {
		t.Fatalf("newer state: %+v %v", state, err)
	}
	q.checkEffects(t, r, 1, 3)
	domain := &q.submit.Domains[0]
	domain.Targets = append(domain.Targets, PhaseResetTarget{Hostname: "node02", DatacenterNodeID: "two"})
	applyTransitionForTest(t, q.ctx, q.pool, baseTransitionArgs(q.tick.RunID, "two", NodeTransitionRoutedToBreakfix, PhaseMNST), baseStateArgs("two", PhaseMNST, PhaseStatusFailed, PhaseNone))
	for _, reason := range []string{"node02", "share evidence"} {
		if reason == "share evidence" {
			q.tick.Spec = []byte(strings.Replace(runningResetSpec, "extra", "mnst", 1))
		}
		failed := q.enqueue(t, PhaseMNST)
		if err = q.process(); err != nil {
			t.Fatal(err)
		}
		got := q.get(t, failed)
		if got.Status != RequestStatusFailed || got.FailureReason == nil || !strings.Contains(*got.FailureReason, reason) {
			t.Fatal(got)
		}
		q.checkEffects(t, failed, 0, 0)
	}
}

// Holding the first row gives us a deterministic boundary after the pending query.
func (q *requestQueue) block(t *testing.T, r *Request, process func() error) (pgx.Tx, <-chan error) {
	t.Helper()
	tx, err := q.pool.Begin(q.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	rows, err := tx.Query(q.ctx, `SELECT request_id FROM screentest_pipeline_requests WHERE tenant_uuid=@tenant AND request_id=@id FOR UPDATE`, pgx.NamedArgs{"tenant": q.tenant, "id": r.RequestID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pgx.CollectExactlyOneRow(rows, pgx.RowTo[uuid.UUID]); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- process() }()
	waitForResetLocks(t, q.ctx, q.pool, tx, 1)
	return tx, done
}

func TestPhaseResetAttemptBoundary(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	spec := q.tick.Spec
	q.tick.Spec = nil
	if err := q.process(); err != nil {
		t.Fatal(err)
	}
	q.tick.Spec = spec
	first := q.enqueue(t, PhaseMNST)
	second := q.enqueue(t, PhaseMNST)
	tx, done := q.block(t, first, q.process)
	third := q.enqueue(t, PhaseMRST)
	if got := q.get(t, second); got.Status != RequestStatusPending {
		t.Fatal(got)
	}
	if err := tx.Commit(q.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for r, want := range map[*Request]RequestStatus{first: RequestStatusApplied, second: RequestStatusApplied, third: RequestStatusPending} {
		if got := q.get(t, r); got.Status != want {
			t.Fatal(got)
		}
	}
	// Simulate a lost acknowledgement and a duplicate still running behind it.
	// Marker inserts suppress duplicates, so count dispatches independently.
	var calls atomic.Int32
	process := func() error {
		return processPendingRequests(q.ctx, q.pool, q.tick, func(ctx context.Context, tx pgx.Tx, r *Request, spec []SpecPhase) (requestOutcome, error) {
			calls.Add(1)
			return dispatchRequest(ctx, tx, r, spec)
		})
	}
	tx, done = q.block(t, third, process)
	duplicate := make(chan error, 1)
	go func() { duplicate <- process() }()
	waitForResetLocks(t, q.ctx, q.pool, tx, 2)
	if err := tx.Commit(q.ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-duplicate; err != nil {
		t.Fatal(err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("dispatched request %d times, want once", got)
	}
	if got := q.get(t, third); got.Status != RequestStatusApplied {
		t.Fatal(got)
	}
	q.checkEffects(t, first, 1, 3)
	q.checkEffects(t, second, 1, 3)
	q.checkEffects(t, third, 1, 1)
}

func TestPhaseResetAttemptFailure(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	first := q.enqueue(t, PhaseMNST)
	middle := q.enqueue(t, PhaseMRST)
	last := q.enqueue(t, PhaseMNST)
	// Fail at the outcome update, after both kinds of reset writes.
	_, err := q.pool.Exec(q.ctx, `ALTER TABLE screentest_pipeline_requests ADD CONSTRAINT fail_mrst CHECK (request_id <> '`+middle.RequestID.String()+`' OR status='pending')`)
	if err != nil {
		t.Fatal(err)
	}
	if q.process() == nil || q.get(t, first).Status != RequestStatusApplied || q.get(t, middle).Status != RequestStatusPending || q.get(t, last).Status != RequestStatusPending {
		t.Fatal("failed request did not stop the tick")
	}
	q.checkEffects(t, middle, 0, 0)
	if _, err = q.pool.Exec(q.ctx, `ALTER TABLE screentest_pipeline_requests DROP CONSTRAINT fail_mrst`); err != nil {
		t.Fatal(err)
	}
	if err = q.process(); err != nil {
		t.Fatal(err)
	}
	q.checkEffects(t, first, 1, 3)
	q.checkEffects(t, middle, 1, 1)
	q.checkEffects(t, last, 1, 3)
	pending := q.enqueue(t, PhaseMNST)
	spec := q.tick.Spec
	q.tick.Spec = []byte("invalid")
	if q.process() == nil {
		t.Fatal("accepted malformed running spec")
	}
	q.tick.Spec = spec
	for _, expire := range []bool{false, true} {
		ctx, cancel := context.WithCancel(q.ctx)
		cancel()
		want := context.Canceled
		if expire {
			ctx, cancel = context.WithDeadline(q.ctx, time.Now().Add(-time.Minute))
			cancel()
			want = context.DeadlineExceeded
		}
		if _, e := NewActivities(q.pool, nil, nil).ProcessPendingPipelineRequests(ctx, q.tick); !errors.Is(e, want) {
			t.Fatal(e)
		}
	}
	if got := q.get(t, pending); got.Status != RequestStatusPending {
		t.Fatal(got)
	}
	q.checkEffects(t, pending, 0, 0)
}

func TestPhaseResetRejectsEmptySelection(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	q.submit.Domains[0].Targets = []PhaseResetTarget{}
	request := q.enqueue(t, PhaseMNST)
	if err := q.process(); err != nil {
		t.Fatal(err)
	}
	if got := q.get(t, request); got.Status != RequestStatusFailed {
		t.Fatal(got)
	}
	q.checkEffects(t, request, 0, 0)
}

func TestPhaseResetRejectsInvalidMarkerBeforeWriting(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	q.submit.Domains = append(q.submit.Domains, PhaseResetDomain{
		Name: "z", Total: 1, Targets: []PhaseResetTarget{{Hostname: " ", DatacenterNodeID: "invalid"}},
	})
	request := q.enqueue(t, PhaseMNST)
	if err := q.process(); err != nil {
		t.Fatal(err)
	}
	got := q.get(t, request)
	if got.Status != RequestStatusFailed || got.FailureReason == nil || !strings.Contains(*got.FailureReason, "hostname") {
		t.Fatalf("request = %+v", got)
	}
	q.checkEffects(t, request, 0, 0)
}

func TestPipelineRequestFailures(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	first := q.enqueue(t, PhaseMNST)
	var invalid []*Request
	for _, tc := range []struct{ kind, payload string }{
		{RequestResetFromPhase, `{"phase":"MNST","domains":[{"name":"d","total":2,
 "targets":[{"hostname":"one","datacenter_node_id":"one"}],
 "Targets":[{"hostname":"two","datacenter_node_id":"two"}]}]}`},
		{"future_command", `{"secret":"private-value"}`},
		{RequestResetFromPhase, `{"phase":42,"domains":[]}`},
		{RequestResetFromPhase, `{"phase":"MNST","domains":[{"name":"d","total":1,"targets":[{"hostname":"host","datacenter_node_id":"one"},{"hostname":"other","datacenter_node_id":"two"}]}]}`},
	} {
		r, err := EnqueueRequest(q.ctx, q.pool, EnqueueRequestArgs{RequestID: uuid.New(), Scope: q.tick.Scope, Pipeline: "example", RequestedBy: "operator", Kind: tc.kind, Payload: []byte(tc.payload)})
		if err != nil {
			t.Fatal(err)
		}
		invalid = append(invalid, r)
	}
	last := q.enqueue(t, PhaseMRST)
	if _, err := q.pool.Exec(q.ctx, `ALTER TABLE screentest_pipeline_requests ADD CONSTRAINT fail_record CHECK(status <> 'failed')`); err != nil {
		t.Fatal(err)
	}
	if q.process() == nil || q.get(t, first).Status != RequestStatusApplied || q.get(t, last).Status != RequestStatusPending {
		t.Fatal("failure to record a command outcome must stop processing")
	}
	for _, r := range invalid {
		got, err := GetRequest(q.ctx, q.pool, r.RequestID)
		if err != nil || got.Status != RequestStatusPending {
			t.Fatal(got, err)
		}
	}
	if _, err := q.pool.Exec(q.ctx, `ALTER TABLE screentest_pipeline_requests DROP CONSTRAINT fail_record`); err != nil {
		t.Fatal(err)
	}
	if err := q.process(); err != nil {
		t.Fatal(err)
	}
	for _, r := range invalid {
		got, err := GetRequest(q.ctx, q.pool, r.RequestID)
		q.checkEffects(t, r, 0, 0)
		if err != nil || got.Status != RequestStatusFailed || got.FailureReason == nil || strings.Contains(*got.FailureReason, "private-value") || got.Result != nil || got.ProcessingRunID == nil || *got.ProcessingRunID != q.tick.RunID {
			t.Fatal(got, err)
		}
	}
	if q.get(t, last).Status != RequestStatusApplied {
		t.Fatal("later reset did not run")
	}
	q.checkEffects(t, first, 1, 3)
	q.checkEffects(t, last, 1, 1)
}

func TestRequestKindOrder(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	first := q.enqueue(t, PhaseMNST)
	middle, err := EnqueueRequest(q.ctx, q.pool, EnqueueRequestArgs{RequestID: uuid.New(), Scope: q.tick.Scope, Pipeline: "example", RequestedBy: "operator", Kind: "probe", Payload: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	last := q.enqueue(t, PhaseMRST)
	var order []uuid.UUID
	dispatch := func(ctx context.Context, tx pgx.Tx, r *Request, spec []SpecPhase) (requestOutcome, error) {
		order = append(order, r.RequestID)
		if r.Kind == "probe" {
			return requestOutcome{result: []byte("{}")}, nil
		}
		return dispatchRequest(ctx, tx, r, spec)
	}
	if err = processPendingRequests(q.ctx, q.pool, q.tick, dispatch); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []uuid.UUID{first.RequestID, middle.RequestID, last.RequestID}) {
		t.Fatal(order)
	}
	got, err := GetRequest(q.ctx, q.pool, middle.RequestID)
	if err != nil || got.Status != RequestStatusApplied || string(got.Result) != "{}" {
		t.Fatal(got, err)
	}
}
