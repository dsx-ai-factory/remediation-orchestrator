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

func resetRequestFixture(t *testing.T) (context.Context, *pgxpool.Pool, uuid.UUID, EnqueuePhaseResetArgs) {
	t.Helper()
	pool := dbtest.NewMaestroTestDB(t)
	tenant := uuid.New()
	ctx := tenantcontext.WithTenantUUIDInContext(t.Context(), tenant.String())
	_, err := pool.Exec(ctx, `INSERT INTO screentest_pipelines(tenant_uuid,script_name,entrypoint_name,name)
		VALUES (@tenant,'reset.star','main','example')`, pgx.NamedArgs{"tenant": tenant})
	if err != nil {
		t.Fatal(err)
	}
	return ctx, pool, tenant, EnqueuePhaseResetArgs{
		RequestID: uuid.New(), Scope: PipelineScope{ScriptName: "reset.star", EntrypointName: "main"}, Pipeline: "example", Phase: PhaseMNST, RequestedBy: "operator",
		Domains: []PhaseResetDomain{{Name: "d", Total: 2, Targets: []PhaseResetTarget{{Hostname: "node01", DatacenterNodeID: "one"}}}},
	}
}

func TestPhaseResetRequestStorage(t *testing.T) {
	t.Parallel()
	ctx, pool, tenant, args := resetRequestFixture(t)
	first, err := enqueuePhaseReset(ctx, pool, args)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != RequestStatusPending || first.ProcessedAt != nil || first.RequestedAt.IsZero() || first.RequestedBy != args.RequestedBy || first.Scope != args.Scope || first.Pipeline != args.Pipeline {
		t.Fatal(first)
	}
	rows, err := pool.Query(ctx, `SELECT kind='reset_from_phase' AND payload->>'phase'='MNST'
		AND payload->'domains'=@domains::jsonb AND result IS NULL AND failure_reason IS NULL
		FROM screentest_pipeline_requests WHERE tenant_uuid=@tenant AND request_id=@id`,
		pgx.NamedArgs{"tenant": tenant, "id": args.RequestID, "domains": args.Domains})
	if err != nil {
		t.Fatal(err)
	}
	matches, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
	if err != nil || !matches {
		t.Fatalf("stored selection or pending outcome: %v, %v", matches, err)
	}
	other := tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString())
	if _, err = GetRequest(other, pool, args.RequestID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `WITH renamed AS (UPDATE screentest_pipelines SET name='renamed' WHERE tenant_uuid=@tenant RETURNING tenant_uuid)
		INSERT INTO screentest_pipelines(tenant_uuid,script_name,entrypoint_name,name)
		SELECT tenant_uuid,'different.star','main','example' FROM renamed`, pgx.NamedArgs{"tenant": tenant})
	if err != nil {
		t.Fatal(err)
	}
	args.RequestedBy = "someone else"
	args.Domains[0].Targets[0].Hostname = "changed"
	retry, err := enqueuePhaseReset(ctx, pool, args)
	if err != nil || !reflect.DeepEqual(first, retry) {
		t.Fatalf("retry = %+v, %v, want %+v", retry, err, first)
	}
	args.RequestID = uuid.New()
	if _, err = enqueuePhaseReset(ctx, pool, args); !errors.Is(err, errRequestValidation) {
		t.Fatal(err)
	}
	args.Scope.ScriptName = "unregistered.star"
	if _, err = enqueuePhaseReset(ctx, pool, args); !errors.Is(err, errRequestValidation) {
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
	ctx, pool, tenant, args := resetRequestFixture(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	first, err := enqueuePhaseReset(ctx, tx, args)
	if err != nil {
		t.Fatal(err)
	}
	args.RequestID = uuid.New()
	var second *Request
	done := make(chan error, 1)
	go func() { r, e := enqueuePhaseReset(ctx, pool, args); second = r; done <- e }()
	waitForResetLocks(t, ctx, pool, tx, 1)
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if first.Sequence >= second.Sequence || !first.RequestedAt.Before(second.RequestedAt) {
		t.Fatal(first, second)
	}
	_, err = pool.Exec(ctx, `UPDATE screentest_pipeline_requests SET requested_at=@at
		WHERE tenant_uuid=@tenant AND request_id=@id`,
		pgx.NamedArgs{"at": first.RequestedAt, "tenant": tenant, "id": second.RequestID})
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
	ctx, pool, tenant, args := resetRequestFixture(t)
	request, err := enqueuePhaseReset(ctx, pool, args)
	if err != nil {
		t.Fatal(err)
	}
	other := uuid.New()
	run := createPipelineRunWithIdentity(t, ctxWithTenant(t, other), pool, other, "foreign", args.Scope.ScriptName, args.Scope.EntrypointName)
	_, err = pool.Exec(ctx, `
		UPDATE screentest_pipeline_requests
		SET status='applied', processed_at=now(), processing_run_id=@run, result='{"phases":["MNST"]}'
		WHERE tenant_uuid=@tenant AND request_id=@request`, pgx.NamedArgs{"tenant": tenant, "request": request.RequestID, "run": run.ID})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
		t.Fatalf("foreign processing run: %v, want foreign key violation", err)
	}
}
