// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/tenantcontext"
)

func enqueuePhaseReset(ctx context.Context, db txBeginner, args EnqueuePhaseResetArgs) (*Request, error) {
	a, err := args.RequestArgs()
	if err != nil {
		return nil, err
	}
	return EnqueueRequest(ctx, db, a)
}

func resetRequestFixture(t *testing.T) (*registryFixture, EnqueuePhaseResetArgs) {
	t.Helper()
	f := newRegistryFixture(t, dbtest.NewMaestroTestDB(t))
	scope := PipelineScope{ScriptName: "reset.star", EntrypointName: "main"}
	registration := tick(t, f.script(t, scope.ScriptName), scope, "example", "x")
	f.register(t, registration)
	return f, EnqueuePhaseResetArgs{
		RequestID: uuid.New(), Scope: scope, Pipeline: registration.Name, Phase: PhaseMNST, RequestedBy: "operator",
		Domains: []PhaseResetDomain{{Name: "d", Total: 2, Targets: []PhaseResetTarget{{Hostname: "node01", DatacenterNodeID: "one"}}}},
	}
}

func TestPhaseResetRequestStorage(t *testing.T) {
	t.Parallel()
	f, args := resetRequestFixture(t)
	first, err := enqueuePhaseReset(f.ctx, f.pool, args)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != RequestStatusPending || first.ProcessedAt != nil || first.RequestedAt.IsZero() || first.RequestedBy != args.RequestedBy || first.Scope != args.Scope || first.Pipeline != args.Pipeline {
		t.Fatal(first)
	}
	rows, err := f.pool.Query(f.ctx, `SELECT kind='reset_from_phase' AND payload->>'phase'='MNST'
		AND payload->'domains'=@domains::jsonb AND result IS NULL AND failure_reason IS NULL
		FROM screentest_pipeline_requests WHERE tenant_uuid=@tenant AND request_id=@id`,
		pgx.NamedArgs{"tenant": f.tenant, "id": args.RequestID, "domains": args.Domains})
	if err != nil {
		t.Fatal(err)
	}
	matches, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
	if err != nil || !matches {
		t.Fatalf("stored selection or pending outcome: %v, %v", matches, err)
	}
	other := tenantcontext.WithTenantUUIDInContext(f.ctx, uuid.NewString())
	if _, err = GetRequest(other, f.pool, args.RequestID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	f.register(t, tick(t, f.script(t, args.Scope.ScriptName), args.Scope, "renamed", "x"))
	claimant := PipelineScope{ScriptName: "different.star", EntrypointName: "main"}
	f.register(t, tick(t, f.script(t, claimant.ScriptName), claimant, args.Pipeline, "x"))
	args.RequestedBy = "someone else"
	args.Domains[0].Targets[0].Hostname = "changed"
	retry, err := enqueuePhaseReset(f.ctx, f.pool, args)
	if err != nil || !reflect.DeepEqual(first, retry) {
		t.Fatalf("retry = %+v, %v, want %+v", retry, err, first)
	}
	args.RequestID = uuid.New()
	if _, err = enqueuePhaseReset(f.ctx, f.pool, args); !errors.Is(err, errRequestValidation) {
		t.Fatal(err)
	}
	args.Scope.ScriptName = "unregistered.star"
	if _, err = enqueuePhaseReset(f.ctx, f.pool, args); !errors.Is(err, errRequestValidation) {
		t.Fatalf("unregistered pipeline: %v", err)
	}
}

func waitForResetLocks(t *testing.T, ctx context.Context, pool *pgxpool.Pool, blocker pgx.Tx, count int) {
	t.Helper()
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		// A second row waiter can be blocked by the first waiter rather
		// than directly by the test transaction. Follow the entire chain.
		rows, err := pool.Query(deadline, `
			WITH RECURSIVE blocked(pid) AS (
				SELECT @pid::integer
				UNION
				SELECT a.pid FROM pg_stat_activity a
				JOIN blocked b ON b.pid = ANY(pg_blocking_pids(a.pid))
			)
			SELECT count(*) - 1 FROM blocked`, pgx.NamedArgs{"pid": int64(blocker.Conn().PgConn().PID())})
		if err != nil {
			t.Fatal(err)
		}
		waiting, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int])
		if err != nil {
			t.Fatal(err)
		}
		if waiting == count {
			return
		}
	}
}

func TestPhaseResetEnqueueOrder(t *testing.T) {
	t.Parallel()
	f, args := resetRequestFixture(t)
	tx, err := f.pool.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(f.ctx)
	first, err := enqueuePhaseReset(f.ctx, tx, args)
	if err != nil {
		t.Fatal(err)
	}
	args.RequestID = uuid.New()
	var second *Request
	done := make(chan error, 1)
	go func() { r, e := enqueuePhaseReset(f.ctx, f.pool, args); second = r; done <- e }()
	waitForResetLocks(t, f.ctx, f.pool, tx, 1)
	if err = tx.Commit(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if first.Sequence >= second.Sequence || !first.RequestedAt.Before(second.RequestedAt) {
		t.Fatal(first, second)
	}
	_, err = f.pool.Exec(f.ctx, `UPDATE screentest_pipeline_requests SET requested_at=@at
		WHERE tenant_uuid=@tenant AND request_id=@id`,
		pgx.NamedArgs{"at": first.RequestedAt, "tenant": f.tenant, "id": second.RequestID})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("duplicate request time: %v, want unique violation", err)
	}
}

func TestPipelineRequestCheckConstraints(t *testing.T) {
	t.Parallel()
	q := newRequestQueue(t)
	request := q.enqueue(t, PhaseMNST)
	params := pgx.NamedArgs{"tenant": q.tenant, "id": request.RequestID, "run": q.tick.RunID}
	// Every non-pending status needs both fields, even when testing an unknown status.
	const processed = "processed_at=now(), processing_run_id=@run"
	for _, set := range []string{
		"kind=' '",
		"kind=E'\\t'",
		"requested_by=' '",
		"requested_by=E'\\n'",
		"payload='[]'",
		"payload='null'",
		"processed_at=now()",
		"processing_run_id=@run",
		"result='{}'",
		"failure_reason='broken'",
		"status='other', " + processed,
		"status='applied', " + processed,
		"status='failed', " + processed,
		"status='applied', result='[]', " + processed,
		"status='failed', failure_reason=' ', " + processed,
	} {
		_, err := q.pool.Exec(q.ctx, "UPDATE screentest_pipeline_requests SET "+set+" WHERE tenant_uuid=@tenant AND request_id=@id", params)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
			t.Fatalf("%s: %v, want check violation", set, err)
		}
	}
}

func TestPhaseResetRejectsForeignProcessingRun(t *testing.T) {
	t.Parallel()
	f, args := resetRequestFixture(t)
	request, err := enqueuePhaseReset(f.ctx, f.pool, args)
	if err != nil {
		t.Fatal(err)
	}
	other := uuid.New()
	run := createPipelineRunWithIdentity(t, ctxWithTenant(t, other), f.pool, other, "foreign", args.Scope.ScriptName, args.Scope.EntrypointName)
	_, err = f.pool.Exec(f.ctx, `
		UPDATE screentest_pipeline_requests
		SET status='applied', processed_at=now(), processing_run_id=@run, result='{"phases":["MNST"]}'
		WHERE tenant_uuid=@tenant AND request_id=@request`, pgx.NamedArgs{"tenant": f.tenant, "request": request.RequestID, "run": run.ID})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("foreign processing run: %v, want foreign key violation", err)
	}
}
