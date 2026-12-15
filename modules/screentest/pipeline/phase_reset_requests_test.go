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
		Targets: []PhaseResetTarget{{Hostname: "node01", DatacenterNodeID: "one", Domain: "d"}}, Domains: []PhaseResetDomain{{Name: "d", Selected: 1, Total: 2}},
	}
}

func TestPhaseResetRequestStorage(t *testing.T) {
	ctx, pool, tenant, args := resetRequestFixture(t)
	first, err := EnqueuePhaseReset(ctx, pool, args)
	if err != nil {
		t.Fatal(err)
	}
	if first.Status != "pending" || first.ProcessedAt != nil || first.RequestedAt.IsZero() || !reflect.DeepEqual(first.EnqueuePhaseResetArgs, args) {
		t.Fatal(first)
	}
	other := tenantcontext.WithTenantUUIDInContext(ctx, uuid.NewString())
	if _, err = GetPhaseResetRequest(other, pool, args.RequestID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `WITH renamed AS (UPDATE screentest_pipelines SET name='renamed' WHERE tenant_uuid=@tenant RETURNING tenant_uuid)
		INSERT INTO screentest_pipelines(tenant_uuid,script_name,entrypoint_name,name)
		SELECT tenant_uuid,'different.star','main','example' FROM renamed`, pgx.NamedArgs{"tenant": tenant})
	if err != nil {
		t.Fatal(err)
	}
	args.RequestedBy = "someone else"
	args.Targets[0].Hostname = "changed"
	retry, err := EnqueuePhaseReset(ctx, pool, args)
	if err != nil || !reflect.DeepEqual(first, retry) {
		t.Fatalf("retry = %+v, %v, want %+v", retry, err, first)
	}
	args.RequestID = uuid.New()
	if _, err = EnqueuePhaseReset(ctx, pool, args); !errors.Is(err, ErrResetValidation) {
		t.Fatal(err)
	}
}

func waitForResetLock(t *testing.T, ctx context.Context, pool *pgxpool.Pool, blocker pgx.Tx) {
	t.Helper()
	deadline, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		var waiting bool
		err := pool.QueryRow(deadline, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE @pid = ANY(pg_blocking_pids(pid)))`, pgx.NamedArgs{"pid": int64(blocker.Conn().PgConn().PID())}).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting {
			return
		}
	}
}

func TestPhaseResetEnqueueOrder(t *testing.T) {
	ctx, pool, tenant, args := resetRequestFixture(t)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	first, err := EnqueuePhaseReset(ctx, tx, args)
	if err != nil {
		t.Fatal(err)
	}
	args.RequestID = uuid.New()
	var second *PhaseResetRequest
	done := make(chan error, 1)
	go func() { r, e := EnqueuePhaseReset(ctx, pool, args); second = r; done <- e }()
	waitForResetLock(t, ctx, pool, tx)
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if first.Sequence >= second.Sequence || !first.RequestedAt.Before(second.RequestedAt) {
		t.Fatal(first, second)
	}
	for set, code := range map[string]string{"requested_at=@at": "23505", "requested_by=' '": "23514", "status='applied'": "23514", "status='rejected'": "23514", "status='other'": "23514"} {
		params := pgx.NamedArgs{"at": first.RequestedAt, "tenant": tenant, "id": args.RequestID}
		_, err = pool.Exec(ctx, "UPDATE screentest_pipeline_phase_reset_requests SET "+set+" WHERE tenant_uuid=@tenant AND request_id=@id", params)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != code {
			t.Fatalf("%s: %v", set, err)
		}
	}
}
