// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package schema_test

import (
	"errors"
	"testing"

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
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT scheduler_workload IS NULL AND pg_typeof(scheduler_workload) = 'jsonb'::regtype
		FROM slurm_nodes WHERE node_id = 'node01'`).Scan(&ok); err != nil || !ok {
		t.Fatalf("expected nullable workload on existing node: %v, %v", ok, err)
	}
	const insert = `INSERT INTO slurm_workload_snapshots (tenant_uuid, read_at) SELECT tenant_uuid, now() FROM slurm_nodes`
	if _, err := pool.Exec(ctx, insert); err != nil {
		t.Fatal(err)
	}
	_, err := pool.Exec(ctx, insert)
	if pgErr, isPG := errors.AsType[*pgconn.PgError](err); !isPG || pgErr.Code != "23505" {
		t.Fatalf("duplicate snapshot: %v", err)
	}
	schematest.MigrateTo(t, pool, 274)
	if err := pool.QueryRow(ctx, `SELECT reason = 'drained' AND scontrol_state = '{IDLE}'
		AND to_regclass('slurm_workload_snapshots') IS NULL
		AND NOT (to_jsonb(n) ? 'scheduler_workload')
		FROM slurm_nodes n WHERE node_id = 'node01'`).Scan(&ok); err != nil || !ok {
		t.Fatalf("unexpected state after rollback: %v, %v", ok, err)
	}
}
