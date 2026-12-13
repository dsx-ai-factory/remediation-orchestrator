// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/dsx-ai-factory/remediation-orchestrator/schema/schematest"
	"github.com/dsx-ai-factory/remediation-orchestrator/sdk/dbtest"
)

func TestSlurmWorkloadSnapshotMigration(t *testing.T) {
	ctx := t.Context()
	pool := dbtest.NewMaestroTestDBNoMigrate(t)
	// Seed an ordinary node before the legacy key was added.
	schematest.MigrateTo(t, pool, 8)
	if _, err := pool.Exec(ctx, `INSERT INTO slurm_nodes (node_id, scontrol_state, reason)
		VALUES ('node01', '{IDLE}', 'drained')`); err != nil {
		t.Fatal(err)
	}
	schematest.MigrateTo(t, pool, 274)
	schematest.MigrateTo(t, pool, 275)
	check := func(query string) {
		t.Helper()
		rows, err := pool.Query(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[bool])
		if err != nil || !ok {
			t.Fatalf("expected one true result for %s: %v, %v", query, ok, err)
		}
	}
	check(`SELECT scheduler_workload IS NULL AND pg_typeof(scheduler_workload) = 'jsonb'::regtype
		FROM slurm_nodes WHERE node_id = 'node01'`)
	const insert = `INSERT INTO slurm_workload_snapshots (tenant_uuid, read_at)
		SELECT tenant_uuid, now() - interval '1 minute' FROM slurm_nodes`
	check(insert + ` RETURNING id <> '00000000-0000-0000-0000-000000000000'::uuid
		AND created_at = now() AND updated_at = now() AND read_at < created_at`)
	_, err := pool.Exec(ctx, insert)
	if pgErr, isPG := errors.AsType[*pgconn.PgError](err); !isPG || pgErr.Code != "23505" {
		t.Fatalf("duplicate snapshot: %v", err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO slurm_workload_snapshots (read_at) VALUES (now())`)
	if pgErr, isPG := errors.AsType[*pgconn.PgError](err); !isPG || pgErr.Code != "23502" {
		t.Fatalf("missing tenant: %v", err)
	}
	schematest.MigrateTo(t, pool, 274)
	check(`SELECT reason = 'drained' AND scontrol_state = '{IDLE}'
		AND to_regclass('slurm_workload_snapshots') IS NULL
		AND NOT (to_jsonb(n) ? 'scheduler_workload')
		FROM slurm_nodes n WHERE node_id = 'node01'`)
}
